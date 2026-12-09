package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	rejectedDecision = "该决策未接受此次提交"
	expiredDecision  = "卡片已过交互时限，可发送 /decision 查看当前待办。"
)

var (
	errEventPage            = errors.New("试点事件页暂不可读")
	errEventPageUnavailable = errors.New("试点事件页返回服务暂不可用")
	errOutbox               = errors.New("试点投递暂未确认")
)

// 与 Decision 领域标识一致，整段仍只能作为一个 URL 路径段。
var decisionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

type pilot struct {
	bff          backend
	dir          string
	mu           sync.Mutex
	sendMu       sync.Mutex
	state        state
	persistState func(string, state) error
	sendingCard  string
	broken       bool
	callbackInit sync.Once
	callbackSlot chan struct{}
}

func (p *pilot) save() error {
	write := p.persistState
	if write == nil {
		write = persist
	}
	if err := write(p.dir, p.state); err != nil {
		p.broken = true
		return err
	}
	return nil
}

func (p *pilot) lockCallback(ctx context.Context) error {
	p.callbackInit.Do(func() { p.callbackSlot = make(chan struct{}, 1) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.callbackSlot <- struct{}{}:
		if err := ctx.Err(); err != nil {
			p.unlockCallback()
			return err
		}
		return nil
	}
}

func (p *pilot) unlockCallback() {
	<-p.callbackSlot
}

func (p *pilot) currentSession(ctx context.Context) (session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session{}, err
	}
	if p.broken {
		return session{}, errState
	}
	return p.state.Session, nil
}

func (p *pilot) message(ctx context.Context, id, text string) error {
	if id == "" || len(id) > 256 || strings.TrimSpace(text) == "" || !utf8.ValidString(text) || len(text) > 4096 {
		return nil
	}
	if err := p.lockCallback(ctx); err != nil {
		return err
	}
	defer p.unlockCallback()
	s, err := p.currentSession(ctx)
	if err != nil {
		return err
	}
	scopeKey := p.bff.scope.digest()
	if !s.valid() {
		var out struct {
			ID, Code string
			Binding  struct {
				ProjectID  string
				DispatchID string
			}
		}
		status, err := p.bff.call(ctx, http.MethodPost, "/api/projects/"+p.bff.scope.Project+"/goals",
			map[string]string{"requestId": p.bff.scope.goalRequest()}, &out)
		candidate := session{ID: out.ID, Dispatch: out.Binding.DispatchID}
		if err != nil {
			return err
		}
		if status == http.StatusConflict {
			return p.rejectMessage(ctx, id, out.Code)
		}
		if (status != 200 && status != 201) || out.Binding.ProjectID != p.bff.scope.Project || candidate != canonicalSession(p.bff.scope) {
			return errUpstream
		}
		p.mu.Lock()
		if ctx.Err() != nil {
			p.mu.Unlock()
			return ctx.Err()
		}
		p.state.Session = candidate
		err = p.save()
		p.mu.Unlock()
		if err != nil {
			return err
		}
		s = candidate
	}
	switch strings.TrimSpace(text) {
	case "/start":
		return p.queueText(ctx, stable(scopeKey, "start"), "试点会话已打开。可发送合成消息，用 /decision 查看待拍板卡片。")
	case "/decision":
		return p.prepareDecision(ctx, s, id)
	default:
		var problem struct{ Code string }
		status, err := p.bff.call(ctx, http.MethodPost, "/api/dispatches/"+s.Dispatch+"/messages",
			map[string]string{"messageId": stable(scopeKey, id), "text": text}, &problem)
		if err != nil {
			return err
		}
		switch status {
		case http.StatusAccepted:
			return nil
		case http.StatusConflict:
			return p.rejectMessage(ctx, id, problem.Code)
		default:
			return errUpstream
		}
	}
}

func (p *pilot) queueText(ctx context.Context, id, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.broken {
		return errState
	}
	if p.state.hasDelivery(id) {
		return nil
	}
	if err := p.state.enqueue(id, "text", map[string]string{"text": text}); err != nil {
		return err
	}
	return p.save()
}

func (p *pilot) rejectMessage(ctx context.Context, id, code string) error {
	text := "消息未入账：会话暂不能接收这个请求。"
	switch code {
	case "SESSION_PROJECT_ARCHIVED", "SESSION_PROJECT_INACTIVE":
		text = "消息未入账：试点项目已停用。"
	case "SESSION_DRAFT_CHANGED":
		text = "消息未入账：会话绑定的草稿版本已变更。"
	case "SESSION_MESSAGE_ID_CONFLICT":
		text = "消息未入账：该消息标识已用于其他输入。"
	}
	return p.queueText(ctx, stable(p.bff.scope.digest(), "feedback", id), text)
}

func (s session) valid() bool { return safeID.MatchString(s.ID) && s.Dispatch == "super-"+s.ID }

type decision struct {
	ID, DispatchID, Level, Question, State, Resolution, Reason, By string
	Blocking                                                       bool
}

type decisionList struct {
	DispatchID                  string
	CanResolve, ProjectInactive bool
	Decisions                   []decision
}

func (p *pilot) decisions(ctx context.Context, s session) (decisionList, error) {
	var out decisionList
	status, err := p.bff.call(ctx, http.MethodGet, "/api/dispatches/"+s.Dispatch+"/decisions", nil, &out)
	if err != nil {
		return decisionList{}, err
	}
	if status != http.StatusOK || out.DispatchID != s.Dispatch {
		return decisionList{}, errUpstream
	}
	return out, nil
}

func (list decisionList) pending(d decision) bool {
	return list.CanResolve && !list.ProjectInactive && d.Level == "L2" && d.State == "waiting" && d.Blocking
}

func (list decisionList) find(id string) decision {
	for _, d := range list.Decisions {
		if d.ID == id && d.DispatchID == list.DispatchID && d.Level == "L2" {
			return d
		}
	}
	return decision{}
}

func (p *pilot) prepareDecision(ctx context.Context, s session, messageID string) error {
	list, err := p.decisions(ctx, s)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.broken {
		return errState
	}
	requestID := stable(p.state.Scope, "decision-request", messageID)
	if p.state.hasDelivery(requestID) {
		return nil
	}
	var selected, reclaim decision
	var reclaimedAt time.Time
	now := time.Now()
	for _, d := range list.Decisions {
		if d.DispatchID != list.DispatchID || !decisionIDPattern.MatchString(d.ID) || !list.pending(d) || d.ID == p.sendingCard {
			continue
		}
		active, attempted, last := p.state.cardDelivery(d.ID, now)
		if active {
			continue
		}
		if !attempted {
			selected = d
			break
		}
		if reclaim.ID == "" || last.Before(reclaimedAt) {
			reclaim, reclaimedAt = d, last
		}
	}
	if selected.ID == "" {
		selected = reclaim
	}
	if selected.ID == "" {
		if err := p.state.enqueue(requestID, "text", map[string]string{"text": "当前没有需要新发卡的 L2 决策。"}); err != nil {
			return err
		}
	} else {
		binding := &cardBinding{DecisionID: selected.ID, Nonce: rand.Text()}
		item := delivery{ID: requestID, Kind: "interactive", Card: binding}
		if err := p.state.enqueueItem(item, card(selected, binding.Nonce)); err != nil {
			return err
		}
	}
	return p.save()
}

func (p *pilot) action(ctx context.Context, decisionID, nonce, messageID, resolution, reason string) (string, error) {
	if !decisionIDPattern.MatchString(decisionID) || nonce == "" || messageID == "" ||
		(resolution != "approved" && resolution != "rejected") {
		return "", nil
	}
	if err := p.lockCallback(ctx); err != nil {
		return "", err
	}
	defer p.unlockCallback()
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return "", err
	}
	if p.broken {
		p.mu.Unlock()
		return "", errState
	}
	s := p.state.Session
	var bound, expired bool
	for _, receipt := range p.state.Retired {
		if receipt.Status == "sent" && receipt.Card != nil && receipt.Card.DecisionID == decisionID && receipt.Card.MessageID == messageID &&
			subtle.ConstantTimeCompare([]byte(nonce), []byte(receipt.Card.Nonce)) == 1 {
			bound = receipt.activeCard(time.Now())
			expired = !bound
			break
		}
	}
	p.mu.Unlock()
	if expired {
		return expiredDecision, nil
	}
	if !s.valid() || !bound {
		return "", nil
	}
	list, err := p.decisions(ctx, s)
	if err != nil {
		return "", err
	}
	d := list.find(decisionID)
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 500 || !utf8.ValidString(reason) {
		return "请填写不超过 500 字的拍板理由", nil
	}
	sameConclusion := func(d decision) bool {
		return d.State == "resolved" && d.Resolution == resolution && d.Reason == reason && d.By == p.bff.scope.Role
	}
	if list.CanResolve && !list.ProjectInactive && sameConclusion(d) {
		return "已记录同一结论", nil
	}
	if !list.pending(d) {
		return rejectedDecision, nil
	}
	status, err := p.bff.call(ctx, http.MethodPost, "/api/dispatches/"+s.Dispatch+"/decisions/"+decisionID+"/resolve",
		map[string]string{"resolution": resolution, "reason": reason}, nil)
	if err != nil {
		return "", err
	}
	if status == http.StatusOK {
		return "结论已落账", nil
	}
	if status != http.StatusConflict {
		return "", errUpstream
	}
	list, err = p.decisions(ctx, s)
	if err != nil {
		return "", err
	}
	if list.CanResolve && !list.ProjectInactive && sameConclusion(list.find(decisionID)) {
		return "已记录同一结论", nil
	}
	return rejectedDecision, nil
}

func (p *pilot) poll(ctx context.Context) error {
	p.mu.Lock()
	if p.broken {
		p.mu.Unlock()
		return errState
	}
	s, cursor := p.state.Session, p.state.Cursor
	full := p.state.pendingCount() > queueLimit-25
	p.mu.Unlock()
	if !s.valid() {
		return nil
	}
	var page struct {
		SessionID, DispatchID, NextCursor string
		Events                            []sessionEvent
	}
	query := url.Values{"after": {cursor}, "limit": {"25"}}
	status, err := p.bff.call(ctx, http.MethodGet, "/api/sessions/"+s.ID+"/events?"+query.Encode(), nil, &page)
	if err != nil {
		return err
	}
	if status == http.StatusServiceUnavailable {
		return errEventPageUnavailable
	}
	if status != 200 || page.SessionID != s.ID || page.DispatchID != s.Dispatch || page.NextCursor == "" {
		return errUpstream
	}
	if full || cursor == page.NextCursor {
		return nil
	}
	// 事件流只降级为 resolved 时，回读同会话原生结论再生成摘要。
	var outcomes map[string]string
	for _, event := range page.Events {
		if event.Type == "decision" && event.Data["state"] == "resolved" {
			list, err := p.decisions(ctx, s)
			if err != nil {
				return err
			}
			outcomes = make(map[string]string)
			for _, decision := range list.Decisions {
				if decision.DispatchID == s.Dispatch && (decision.State == "resolved" || decision.State == "expired") {
					outcomes[decision.ID] = decision.Resolution
				}
			}
			break
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken {
		return errState
	}
	queued := len(p.state.Queue)
	if len(page.Events) > 25 || p.state.pendingCount()+len(page.Events) > queueLimit {
		return nil // 先投递现有积压，完整保留原游标，下一轮再读这一页。
	}
	for _, event := range page.Events {
		if event.Type == "decision" && event.Data["state"] == "resolved" {
			event.Data["resolution"] = outcomes[event.Data["decisionId"]]
		}
		if text := renderEvent(event); text != "" && event.ID != "" {
			// 让单条异常长的摘要保持可投递，避免挡住后续游标页。
			characters := []rune(text)
			if len(characters) > 6000 {
				text = string(characters[:6000]) + "…"
			}
			if err := p.state.enqueue(stable(p.state.Scope, event.ID), "text", map[string]string{"text": text}); err != nil {
				p.state.Queue = p.state.Queue[:queued]
				return err
			}
		}
	}
	p.state.Cursor = page.NextCursor
	return p.save()
}

func (p *pilot) sendNext(ctx context.Context, send func(context.Context, delivery) (string, error)) error {
	// 唯一出站消费者按顺序发送。共享状态锁只在读写队列与落盘时持有。
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	pollErr := p.poll(ctx)
	if pollErr != nil && !errors.Is(pollErr, errEventPageUnavailable) {
		return errors.Join(errEventPage, pollErr)
	}
	sendErr := p.sendQueued(ctx, pollErr != nil, send)
	if sendErr != nil {
		sendErr = errors.Join(errOutbox, sendErr)
	}
	if pollErr != nil {
		pollErr = errors.Join(errEventPage, pollErr)
	}
	return errors.Join(pollErr, sendErr)
}

func (p *pilot) sendQueued(ctx context.Context, confirmSession bool, send func(context.Context, delivery) (string, error)) error {
	p.mu.Lock()
	if p.broken {
		p.mu.Unlock()
		return errState
	}
	var item delivery
	now := time.Now()
	for _, queued := range p.state.Queue {
		if !now.Before(queued.RetryAt) {
			item = queued
			break
		}
	}
	s := p.state.Session
	p.mu.Unlock()
	if item.ID == "" {
		return nil
	}
	if _, err := p.bff.lease(ctx); err != nil {
		return err
	}
	if item.Kind == "interactive" && item.Card == nil {
		return p.markDelivery(item.ID, "withdrawn", "")
	}
	// 503 时由同一派发的原生 Decision 读取确认 Session 权限。租约只约束时效。
	if confirmSession || item.Kind == "interactive" {
		list, err := p.decisions(ctx, s)
		if err != nil {
			return err
		}
		if item.Kind == "interactive" && !list.pending(list.find(item.Card.DecisionID)) {
			return p.markDelivery(item.ID, "withdrawn", "")
		}
	}
	// 发送之前先持久记录待核。进程退出后保留该状态，避免超出平台去重窗口重发。
	if err := p.markDelivery(item.ID, "unknown", ""); err != nil {
		return err
	}
	defer func() {
		p.mu.Lock()
		p.sendingCard = ""
		p.state.reserved = false
		p.mu.Unlock()
	}()
	expires, err := p.bff.lease(ctx)
	if err != nil {
		return errors.Join(err, p.restoreUnsent(item, 0))
	}
	sendCtx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	messageID, err := send(sendCtx, item)
	if err != nil {
		switch {
		case errors.Is(err, errBeforeSend):
			return errors.Join(err, p.restoreUnsent(item, 0))
		case errors.Is(err, errRateLimit) && item.Retries < 2:
			// 平台确认未发送时按 2、4 秒退避，重启保留次数和原幂等 ID。
			return errors.Join(err, p.restoreUnsent(item, (2*time.Second)<<item.Retries))
		case errors.Is(err, errRateLimit), errors.Is(err, errNotSent):
			if saveErr := p.markDelivery(item.ID, "failed", ""); saveErr != nil {
				return saveErr
			}
		}
		return err
	}
	if item.Card != nil && messageID == "" {
		return errState
	}
	return p.markDelivery(item.ID, "sent", messageID)
}

func (p *pilot) restoreUnsent(item delivery, delay time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken {
		return errState
	}
	p.state.restoreUnsent(item, delay)
	return p.save()
}

func (p *pilot) markDelivery(id, status, messageID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken {
		return errState
	}
	if !p.state.updateDelivery(id, status, messageID) {
		return errState
	}
	if status == "unknown" {
		p.state.reserved = true
		if receipt := p.state.Retired[id]; receipt.Card != nil {
			p.sendingCard = receipt.Card.DecisionID
		}
	}
	return p.save()
}

func card(d decision, nonce string) map[string]any {
	plain := func(content string) map[string]string {
		return map[string]string{"tag": "plain_text", "content": content}
	}
	button := func(label, style, resolution string) map[string]any {
		return map[string]any{"tag": "button", "type": style, "text": plain(label), "name": resolution, "form_action_type": "submit",
			"behaviors": []any{map[string]any{"type": "callback", "value": map[string]string{
				"decision_id": d.ID, "nonce": nonce, "resolution": resolution,
			}}}}
	}
	col := func(btn any) map[string]any {
		return map[string]any{"tag": "column", "width": "weighted", "weight": 1, "elements": []any{btn}}
	}
	return map[string]any{"schema": "2.0", "body": map[string]any{"elements": []any{
		map[string]any{"tag": "div", "text": plain(d.Question)},
		map[string]any{"tag": "form", "name": "decision_form", "elements": []any{
			map[string]any{"tag": "input", "name": "reason", "required": true, "max_length": 500, "placeholder": plain("填写拍板理由")},
			map[string]any{"tag": "column_set", "columns": []any{col(button("批准", "primary", "approved")), col(button("驳回", "default", "rejected"))}},
		}},
	}}}
}
