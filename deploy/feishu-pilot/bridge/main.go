package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	im "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	ws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

type quiet struct{}

func (quiet) Debug(context.Context, ...any) {}
func (quiet) Info(context.Context, ...any)  {}
func (quiet) Warn(context.Context, ...any)  {}
func (quiet) Error(context.Context, ...any) {}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func allowed(s scope, app, tenant, openID, chatID string) bool {
	return s.AppID == app && s.Tenant == tenant && s.OpenID == openID && s.ChatID == chatID
}

func awaitCallback[T any](ctx context.Context, work func(context.Context) (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := work(ctx)
		done <- result{value, err}
	}()
	select {
	case completed := <-done:
		if ctx.Err() == nil {
			return completed.value, completed.err
		}
	case <-ctx.Done():
	}
	// 一次已开始的原子落盘可以收尾，外部只得到待确认，复点走原幂等路径。
	var zero T
	return zero, ctx.Err()
}

func install(p *pilot) *dispatcher.EventDispatcher {
	s := p.bff.scope
	d := dispatcher.NewEventDispatcher("", "")
	d.Config.Logger = quiet{}
	d.OnP2MessageReceiveV1(func(ctx context.Context, e *im.P2MessageReceiveV1) error {
		if e == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil || e.Event == nil ||
			e.Event.Message == nil || e.Event.Sender == nil || e.Event.Sender.SenderId == nil {
			return nil
		}
		h, m, sender := e.EventV2Base.Header, e.Event.Message, e.Event.Sender
		if !allowed(s, h.AppID, h.TenantKey, value(sender.SenderId.OpenId), value(m.ChatId)) ||
			value(m.ChatType) != "p2p" || value(m.MessageType) != "text" || value(sender.SenderType) != "user" ||
			(value(sender.TenantKey) != "" && value(sender.TenantKey) != s.Tenant) {
			return nil
		}
		var body struct{ Text string }
		if json.Unmarshal([]byte(value(m.Content)), &body) != nil {
			return nil
		}
		work, cancel := context.WithTimeout(ctx, 2350*time.Millisecond)
		defer cancel()
		_, err := awaitCallback(work, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, p.message(ctx, value(m.MessageId), body.Text)
		})
		if errors.Is(err, errGrant) {
			return nil
		}
		return err
	}).OnP2CardActionTrigger(func(ctx context.Context, e *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
		if e == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil || e.Event == nil ||
			e.Event.Operator == nil || e.Event.Context == nil || e.Event.Action == nil {
			return nil, nil
		}
		h, c := e.EventV2Base.Header, e.Event
		if !allowed(s, h.AppID, h.TenantKey, c.Operator.OpenID, c.Context.OpenChatID) ||
			(c.Host != "" && c.Host != "im_message") ||
			(value(c.Operator.TenantKey) != "" && value(c.Operator.TenantKey) != s.Tenant) {
			return nil, nil
		}
		nonce, n := c.Action.Value["nonce"].(string)
		decisionID, d := c.Action.Value["decision_id"].(string)
		resolution, r := c.Action.Value["resolution"].(string)
		if !n || !d || !r {
			return nil, nil
		}
		reason, _ := c.Action.FormValue["reason"].(string)
		work, cancel := context.WithTimeout(ctx, 2350*time.Millisecond)
		defer cancel()
		text, err := awaitCallback(work, func(ctx context.Context) (string, error) {
			return p.action(ctx, decisionID, nonce, c.Context.OpenMessageID, resolution, reason)
		})
		if errors.Is(err, errGrant) {
			return nil, nil
		}
		if err != nil && work.Err() != nil {
			return &callback.CardActionTriggerResponse{Toast: &callback.Toast{
				Type: "warning", Content: "暂未确认结论，请稍后用同一理由复点或在网页核对。",
			}}, nil
		}
		if err != nil || text == "" {
			return nil, err
		}
		kind := "warning"
		if text == "结论已落账" || text == "已记录同一结论" {
			kind = "success"
		}
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: kind, Content: text}}, nil
	})
	return d
}

func deliver(client *lark.Client, recipient string) func(context.Context, delivery) (string, error) {
	return func(ctx context.Context, item delivery) (string, error) {
		if item.Kind != "text" && item.Kind != "interactive" {
			return "", errNotSent
		}
		if ctx.Err() != nil {
			return "", errBeforeSend
		}
		req := im.NewCreateMessageReqBuilder().ReceiveIdType("open_id").Body(
			im.NewCreateMessageReqBodyBuilder().ReceiveId(recipient).MsgType(item.Kind).
				Content(string(item.Content)).Uuid(item.ID).Build()).Build()
		send, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := client.Im.V1.Message.Create(send, req)
		if err == nil && res != nil && res.ApiResp != nil && res.StatusCode == http.StatusBadRequest {
			switch res.Code {
			case 230020:
				return "", errRateLimit
			// 飞书文档列明这些响应在校验、权限、限流或卡片构建阶段拒绝请求。
			case 230001, 230006, 230013, 230018, 230019, 230022, 230025, 230028, 230029, 230034,
				230035, 230036, 230038, 230053, 230054, 230055, 230075, 230099, 232009:
				return "", errNotSent
			}
		}
		if err != nil || res == nil || !res.Success() || res.Data == nil || value(res.Data.MessageId) == "" {
			return "", errors.New("飞书投递状态待核")
		}
		return value(res.Data.MessageId), nil
	}
}

func sendDiagnostic(err error) string {
	if err == nil {
		return "ok"
	}
	var codes []string
	if errors.Is(err, errEventPage) {
		codes = append(codes, "event_page_unavailable")
	}
	if errors.Is(err, errOutbox) {
		switch {
		case errors.Is(err, errState):
			codes = append(codes, "outbox_state_unavailable")
		case errors.Is(err, errGrant), errors.Is(err, errBeforeSend):
			codes = append(codes, "outbox_authorization_unavailable")
		case errors.Is(err, errRateLimit):
			codes = append(codes, "outbox_rate_limited")
		case errors.Is(err, errNotSent):
			codes = append(codes, "outbox_not_sent")
		default:
			codes = append(codes, "outbox_unconfirmed")
		}
	}
	return strings.Join(codes, ",")
}

func openPilot(secrets, stateDir string) (*pilot, string, error) {
	s, err := loadScope(secrets)
	if err != nil {
		return nil, "", errors.New("缺少获批的专用试点范围")
	}
	appKey, appErr := privateFile(secrets, "app-secret")
	if appErr != nil || strings.TrimSpace(string(appKey)) == "" {
		return nil, "", errors.New("缺少受管网关凭据")
	}
	current, err := openState(stateDir, s)
	if err != nil {
		return nil, "", err
	}
	p := &pilot{bff: newBackend("http://proxy:8081", s), dir: stateDir, state: current}
	return p, strings.TrimSpace(string(appKey)), nil
}

func run(secrets, stateDir, marker string) error {
	writer, err := lockWriter(stateDir)
	if err != nil {
		return err
	}
	defer writer.Close()
	p, appSecret, err := openPilot(secrets, stateDir)
	if err != nil {
		return err
	}
	s := p.bff.scope
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := p.bff.check(ctx, "/preflight"); err != nil {
		return err
	}
	client := lark.NewClient(s.AppID, appSecret, lark.WithOpenBaseUrl(lark.FeishuBaseUrl), lark.WithLogger(quiet{}))
	mark := func() { _ = os.WriteFile(marker, []byte("connected\n"), 0600) }
	clear := func() { _ = os.Remove(marker) }
	clear()
	defer clear()
	worker := ws.NewClient(s.AppID, appSecret, ws.WithDomain(lark.FeishuBaseUrl),
		ws.WithEventHandler(install(p)), ws.WithLogger(quiet{}),
		ws.WithOnReady(mark), ws.WithOnReconnected(mark), ws.WithOnDisconnected(clear))
	senderDone := make(chan struct{})
	go func() {
		defer close(senderDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		send := deliver(client, s.OpenID)
		lastDiagnostic := "ok"
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(marker); err == nil {
					status := sendDiagnostic(p.sendNext(ctx, send))
					if status != lastDiagnostic {
						fmt.Fprintln(os.Stderr, "试点投递状态", status)
						lastDiagnostic = status
					}
				}
			}
		}
	}()
	err = worker.Start(ctx)
	stop()
	<-senderDone
	// 退出前占住回调槽，等已进入的写操作结束再释放卷锁。
	if closeErr := p.lockCallback(context.Background()); closeErr != nil {
		return closeErr
	}
	if err != nil {
		return errors.New("官方 SDK 长连接未确认")
	}
	return nil
}

func main() {
	marker := filepath.Join("/run/pilot", "connected")
	const secrets, stateDir = "/run/pilot-secrets", "/var/lib/feishu-pilot"
	if len(os.Args) == 2 && os.Args[1] == "proxy" {
		if err := runProxy("/run/proxy-secrets"); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "proxy-health" {
		resp, err := newPilotClient(time.Second).Get("http://127.0.0.1:8081/ready")
		if err != nil {
			os.Exit(1)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "health" {
		if _, err := os.Stat(marker); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "connection" {
		_, err := os.Stat(marker)
		if err != nil && !os.IsNotExist(err) {
			os.Exit(1)
		}
		_ = json.NewEncoder(os.Stdout).Encode(err == nil)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "check" {
		p, _, err := openPilot(secrets, stateDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		ctx := context.Background()
		ready := p.bff.check(ctx, "/ready") == nil
		_, grantErr := p.bff.lease(ctx)
		authorized := grantErr == nil && p.bff.check(ctx, "/preflight") == nil
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"proxyReady":    ready,
			"leaseActive":   grantErr == nil,
			"bffAuthorized": authorized,
			"delivery":      p.state.deliveryCounts(),
		})
		return
	}
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	if err := run(secrets, stateDir, marker); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
