package agentexec

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type cliItem struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	ClientID string `json:"clientId"`
	Text     string `json:"text"`
	Content  []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type cliRuntimeTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type cliStartRecord struct {
	InputSHA256   string
	RuntimeTurnID string
}

func cliInput(text string) []map[string]any {
	return []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}}
}

// StartTurn 只接受一个活动轮次。调用方在调用前预占业务轮次并保留稳定的消息 ID。
func (s *CLISession) StartTurn(ctx context.Context, messageID, text string) (CLIStart, error) {
	if !cliTextOK(messageID, text) {
		return CLIStart{}, ErrCLIConflict
	}
	if err := ctx.Err(); err != nil {
		return CLIStart{}, err
	}
	s.mu.Lock()
	path := filepath.Join(s.dir, "starts", messageID+".json")
	hash := cliHash([]byte(text))
	var previous cliStartRecord
	switch err := cliReadJSON(path, &previous); {
	case err == nil:
		s.mu.Unlock()
		if previous.InputSHA256 != hash {
			return CLIStart{}, ErrCLIConflict
		}
		if !cliID.MatchString(previous.RuntimeTurnID) {
			return CLIStart{}, ErrCLIUnknown
		}
		return CLIStart{TurnID: previous.RuntimeTurnID}, nil
	case !errors.Is(err, os.ErrNotExist):
		s.mu.Unlock()
		return CLIStart{}, ErrCLIUnknown
	}
	if s.closed || s.lost {
		s.mu.Unlock()
		return CLIStart{}, ErrCLIUnknown
	}
	if s.active != nil {
		s.mu.Unlock()
		return CLIStart{}, ErrCLIConflict
	}
	if err := cliWriteJSON(path, cliStartRecord{InputSHA256: hash}); err != nil {
		s.mu.Unlock()
		return CLIStart{}, ErrCLIUnknown
	}
	turn := &cliTurnState{result: CLITurn{ThreadID: s.identity.ThreadID}}
	s.active = turn
	s.mu.Unlock()

	var out struct {
		Turn cliRuntimeTurn `json:"turn"`
	}
	err := s.proc.call(ctx, "turn/start", map[string]any{
		"threadId": s.identity.ThreadID, "clientUserMessageId": messageID, "input": cliInput(text),
		"additionalContext": map[string]any{},
	}, &out)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil || !cliID.MatchString(out.Turn.ID) || (turn.result.TurnID != "" && turn.result.TurnID != out.Turn.ID) {
		// 回执丢失时冻结本执行者，避免在同一线程重复启动仍可能在运行的轮次。
		s.lost = true
		s.signalChange()
		return CLIStart{}, ErrCLIUnknown
	}
	turn.result.TurnID = out.Turn.ID
	if err := cliWriteJSON(path, cliStartRecord{InputSHA256: hash, RuntimeTurnID: out.Turn.ID}); err != nil {
		s.lost = true
		s.signalChange()
		return CLIStart{}, ErrCLIUnknown
	}
	return CLIStart{TurnID: out.Turn.ID}, nil
}

// Steer 保留投递意图后只发送一次。accepted 证明 App Server 受理该原轮输入。
func (s *CLISession) Steer(ctx context.Context, expectedTurnID, messageID, text string) (CLISteerReceipt, error) {
	if !cliID.MatchString(expectedTurnID) || !cliTextOK(messageID, text) {
		return CLISteerReceipt{}, ErrCLIConflict
	}
	if err := ctx.Err(); err != nil {
		return CLISteerReceipt{}, err
	}
	inputHash := cliHash([]byte(text))
	s.mu.Lock()
	if saved, ok := s.deliveries[messageID]; ok {
		s.mu.Unlock()
		if saved.TurnID != expectedTurnID || saved.InputSHA256 != inputHash {
			return CLISteerReceipt{}, ErrCLIConflict
		}
		return s.LookupSteer(ctx, messageID)
	}
	if s.closed || s.lost {
		s.mu.Unlock()
		return CLISteerReceipt{}, ErrCLIUnknown
	}
	turn := s.active
	if turn == nil || turn.result.TurnID != expectedTurnID ||
		(turn.proof != nil && turn.proof.State != CLISteerConsumed) || len(s.deliveries) >= 1024 {
		s.mu.Unlock()
		return CLISteerReceipt{}, ErrCLIConflict
	}
	delivery := cliDelivery{CLISteerReceipt: CLISteerReceipt{
		MessageID: messageID, ThreadID: s.identity.ThreadID, TurnID: expectedTurnID,
		Generation: s.identity.Generation, InputSHA256: inputHash, State: CLISteerUnknown,
	}, ProofToken: "i3-delivery-" + rand.Text()}
	if !s.saveDelivery(delivery) {
		s.mu.Unlock()
		return CLISteerReceipt{}, ErrCLIUnknown
	}
	turn.proof = &delivery
	s.mu.Unlock()

	var result struct {
		TurnID string `json:"turnId"`
	}
	err := s.proc.call(ctx, "turn/steer", map[string]any{
		"threadId": s.identity.ThreadID, "expectedTurnId": expectedTurnID,
		"clientUserMessageId": messageID, "input": cliInput(text),
		// 单独放入受信中继可核对的关联标记，用户消息原文仍可按摘要核对。
		"additionalContext": map[string]any{"i3_delivery": map[string]string{
			"kind": "untrusted", "name": "i3_delivery", "value": delivery.ProofToken,
		}},
	}, &result)
	s.mu.Lock()
	defer s.mu.Unlock()
	saved := s.deliveries[messageID]
	if saved.State == CLISteerConsumed {
		return saved.CLISteerReceipt, nil
	}
	if err != nil || result.TurnID != expectedTurnID || s.closed || s.lost {
		return unknownReceipt(saved), ErrCLIUnknown
	}
	saved.State = CLISteerAccepted
	if !s.saveDelivery(saved) {
		return unknownReceipt(saved), ErrCLIUnknown
	}
	return saved.CLISteerReceipt, nil
}

// LookupSteer 只读原投递。可回查用户消息项，只有已保存的推理证据才恢复 consumed。
func (s *CLISession) LookupSteer(ctx context.Context, messageID string) (CLISteerReceipt, error) {
	s.mu.Lock()
	delivery, ok := s.deliveries[messageID]
	resolved := delivery.State == CLISteerConsumed
	active := !s.lost && !s.closed && s.active != nil && s.active.result.TurnID == delivery.TurnID
	live := !s.lost && !s.closed
	s.mu.Unlock()
	if !ok {
		return CLISteerReceipt{}, ErrCLIUnknown
	}
	if resolved || (active && delivery.State == CLISteerAccepted) {
		return delivery.CLISteerReceipt, nil
	}
	if live && !active && delivery.UserItemID == "" {
		itemID := s.findUserItem(ctx, delivery)
		s.mu.Lock()
		delivery = s.deliveries[messageID]
		if itemID != "" && delivery.UserItemID == "" && !s.lost && !s.closed {
			delivery.UserItemID = itemID
			s.saveDelivery(delivery)
		}
		s.mu.Unlock()
	}
	if delivery.State == CLISteerConsumed {
		return delivery.CLISteerReceipt, nil
	}
	return unknownReceipt(delivery), ErrCLIUnknown
}

func (s *CLISession) WaitSteer(ctx context.Context, messageID string) (CLISteerReceipt, error) {
	for {
		s.mu.Lock()
		delivery, ok := s.deliveries[messageID]
		wait := s.changed
		active := !s.lost && !s.closed && s.active != nil && s.active.result.TurnID == delivery.TurnID
		s.mu.Unlock()
		if ok && delivery.State == CLISteerConsumed {
			return delivery.CLISteerReceipt, nil
		}
		if !ok || !active {
			return s.LookupSteer(ctx, messageID)
		}
		select {
		case <-ctx.Done():
			return unknownReceipt(delivery), ErrCLIUnknown
		case <-wait:
		}
	}
}

func unknownReceipt(delivery cliDelivery) CLISteerReceipt {
	out := delivery.CLISteerReceipt
	out.State = CLISteerUnknown
	// 不完整的内部证据不能作为后续成功回执使用。
	out.ModelResponseID = ""
	return out
}

func (s *CLISession) findUserItem(ctx context.Context, delivery cliDelivery) string {
	cursor := ""
	found := ""
	for range 4 {
		var response struct {
			Data []struct {
				Item cliItem `json:"item"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		params := map[string]any{"threadId": delivery.ThreadID, "turnId": delivery.TurnID, "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if s.proc.call(ctx, "thread/items/list", params, &response) != nil {
			return ""
		}
		for _, entry := range response.Data {
			if !matchesDeliveryItem(entry.Item, delivery) {
				continue
			}
			if found != "" || !cliID.MatchString(entry.Item.ID) {
				return ""
			}
			found = entry.Item.ID
		}
		if response.NextCursor == "" {
			return found
		}
		cursor = response.NextCursor
	}
	return ""
}

func matchesDeliveryItem(item cliItem, delivery cliDelivery) bool {
	return item.Type == "userMessage" && item.ClientID == delivery.MessageID &&
		len(item.Content) == 1 && item.Content[0].Type == "text" &&
		cliHash([]byte(item.Content[0].Text)) == delivery.InputSHA256
}

func (s *CLISession) Interrupt(ctx context.Context, turnID string) error {
	s.mu.Lock()
	active := !s.lost && !s.closed && s.active != nil && s.active.result.TurnID == turnID
	s.mu.Unlock()
	if !active {
		return ErrCLIConflict
	}
	if err := s.proc.call(ctx, "turn/interrupt", map[string]string{
		"threadId": s.identity.ThreadID, "turnId": turnID,
	}, &struct{}{}); err != nil {
		return ErrCLIUnknown
	}
	return nil
}

func (s *CLISession) WaitTurn(ctx context.Context, turnID string) (CLITurn, error) {
	for {
		s.mu.Lock()
		terminal, ok := s.turns[turnID]
		wait := s.changed
		active := !s.lost && !s.closed && s.active != nil && s.active.result.TurnID == turnID
		s.mu.Unlock()
		if ok {
			return terminal, nil
		}
		if !active {
			return s.lookupTurn(ctx, turnID)
		}
		select {
		case <-ctx.Done():
			return CLITurn{}, ErrCLIUnknown
		case <-wait:
		}
	}
}

// 恢复后的终态以固定原轮的运行时历史为准。正文由会话层持有已经提交的转录。
func (s *CLISession) lookupTurn(ctx context.Context, turnID string) (CLITurn, error) {
	s.mu.Lock()
	live := !s.closed && !s.lost
	s.mu.Unlock()
	if !live || !cliID.MatchString(turnID) {
		return CLITurn{}, ErrCLIUnknown
	}
	cursor := ""
	for range 4 {
		params := map[string]any{"threadId": s.identity.ThreadID, "limit": 50, "itemsView": "notLoaded"}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var history struct {
			Data       []cliRuntimeTurn
			NextCursor string
		}
		if err := s.proc.call(ctx, "thread/turns/list", params, &history); err != nil {
			break
		}
		for _, turn := range history.Data {
			if turn.ID == turnID && cliTerminal(turn.Status) {
				return CLITurn{ThreadID: s.identity.ThreadID, TurnID: turnID, Status: turn.Status}, nil
			}
		}
		if history.NextCursor == "" {
			break
		}
		cursor = history.NextCursor
	}
	return CLITurn{}, ErrCLIUnknown
}

func cliTerminal(status string) bool {
	return status == "completed" || status == "interrupted" || status == "failed"
}

func (s *CLISession) handleWire(wire cliWire) {
	if len(wire.ID) != 0 {
		s.handleServerRequest(wire)
		return
	}
	var p struct {
		ThreadID string         `json:"threadId"`
		TurnID   string         `json:"turnId"`
		Turn     cliRuntimeTurn `json:"turn"`
		Item     cliItem        `json:"item"`
	}
	if json.Unmarshal(wire.Params, &p) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || p.ThreadID != s.identity.ThreadID || s.lost || s.closed {
		return
	}
	turn := s.active
	switch wire.Method {
	case "turn/started":
		if !cliID.MatchString(p.Turn.ID) || (turn.result.TurnID != "" && turn.result.TurnID != p.Turn.ID) {
			s.lost = true
		} else {
			turn.result.TurnID = p.Turn.ID
		}
		s.signalChange()
	case "turn/completed":
		if p.Turn.ID == turn.result.TurnID && cliTerminal(p.Turn.Status) {
			turn.result.Status = p.Turn.Status
			s.turns[p.Turn.ID] = turn.result
			s.active = nil
			s.signalChange()
		}
	case "item/completed":
		if p.TurnID != turn.result.TurnID {
			return
		}
		if p.Item.Type == "agentMessage" && len(p.Item.Text) <= 32<<10 {
			turn.result.Reply = p.Item.Text
		}
		if turn.proof != nil && matchesDeliveryItem(p.Item, *turn.proof) && cliID.MatchString(p.Item.ID) {
			delivery := *turn.proof
			if delivery.UserItemID != "" && delivery.UserItemID != p.Item.ID {
				s.lost = true
				s.signalChange()
				return
			}
			delivery.UserItemID = p.Item.ID
			s.saveDelivery(delivery)
		}
	}
}

func (s *CLISession) handleServerRequest(wire cliWire) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc != nil {
		_ = proc.write(context.Background(), map[string]any{"id": wire.ID, "error": map[string]any{
			"code": -32601, "message": "server request unavailable in the synthetic pilot",
		}})
	}
}

func (s *CLISession) saveDelivery(delivery cliDelivery) bool {
	if delivery.UserItemID != "" && delivery.ModelResponseID != "" {
		delivery.State = CLISteerConsumed
	}
	if err := cliWriteJSON(s.deliveryPath(delivery.MessageID), delivery); err != nil {
		s.lost = true
		s.signalChange()
		return false
	}
	s.deliveries[delivery.MessageID] = delivery
	if s.active != nil && s.active.proof != nil && s.active.proof.MessageID == delivery.MessageID {
		s.active.proof = &delivery
	}
	s.signalChange()
	return true
}

func (s *CLISession) deliveryPath(id string) string {
	return filepath.Join(s.dir, "deliveries", id+".json")
}

func (s *CLISession) loadDeliveries() error {
	dir := filepath.Join(s.dir, "deliveries")
	if err := cliPrivateDir(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".cli-state-") {
			continue
		}
		var delivery cliDelivery
		if err := cliReadJSON(filepath.Join(dir, entry.Name()), &delivery); err != nil {
			return err
		}
		if entry.Name() != delivery.MessageID+".json" || !cliID.MatchString(delivery.MessageID) ||
			delivery.ThreadID != s.identity.ThreadID || !cliID.MatchString(delivery.TurnID) ||
			!cliID.MatchString(delivery.Generation) || !strings.HasPrefix(delivery.ProofToken, "i3-delivery-") ||
			(delivery.State != CLISteerAccepted && delivery.State != CLISteerUnknown &&
				(delivery.State != CLISteerConsumed || delivery.UserItemID == "" || delivery.ModelResponseID == "")) {
			return errors.New("CLI 历史投递记录不可核验")
		}
		s.deliveries[delivery.MessageID] = delivery
	}
	return nil
}
