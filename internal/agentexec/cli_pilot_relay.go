package agentexec

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
)

type cliModelRequest struct {
	Model  string `json:"model"`
	Stream bool   `json:"stream"`
	Input  []struct {
		Type    string          `json:"type"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"input"`
}

func (r cliModelRequest) provesDelivery(delivery *cliDelivery) bool {
	var text, token int
	for _, item := range r.Input {
		if item.Type != "message" || item.Role != "user" {
			continue
		}
		var content []struct {
			Type string
			Text string
		}
		if json.Unmarshal(item.Content, &content) != nil {
			continue
		}
		for _, part := range content {
			if part.Type != "input_text" {
				continue
			}
			if strings.Contains(part.Text, delivery.ProofToken) {
				token++
			}
			if token == 1 && cliHash([]byte(part.Text)) == delivery.InputSHA256 {
				text++
			}
		}
	}
	// 文本可能与历史某条消息相同，随机上下文标记只随本次投递进入输入。
	return token == 1 && text == 1
}

func (s *CLISession) relayResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.URL.RawQuery != "" ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.relayToken)) != 1 {
		http.Error(w, "synthetic relay unavailable", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cliLineLimit))
	var input cliModelRequest
	if err != nil || json.Unmarshal(body, &input) != nil || !input.Stream || input.Model != s.pilot.cfg.Model {
		http.Error(w, "synthetic request rejected", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	turn := s.active
	if turn == nil || turn.requestStarted || s.lost || s.closed {
		s.mu.Unlock()
		http.Error(w, "synthetic turn unavailable", http.StatusConflict)
		return
	}
	turn.requestStarted = true
	proof := turn.proof
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		turn.requestStarted = false
		s.mu.Unlock()
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()
	proofID := ""
	if proof != nil && input.provesDelivery(proof) {
		proofID = proof.MessageID
	}
	upstream, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.pilot.endpoint.String(), bytes.NewReader(body))
	if err != nil {
		http.Error(w, "synthetic request unavailable", http.StatusBadGateway)
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Accept", "text/event-stream")
	res, err := s.relayClient.Do(upstream)
	if err != nil {
		http.Error(w, "synthetic inference unavailable", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	contentType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || contentType != "text/event-stream" {
		http.Error(w, "synthetic inference unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 16<<10), cliLineLimit)
	var block, data strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if block.Len()+len(line) >= cliLineLimit {
			return
		}
		block.WriteString(line)
		block.WriteByte('\n')
		if strings.HasPrefix(line, "data:") {
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			data.WriteByte('\n')
		}
		if line != "" {
			continue
		}
		allowed, terminal := true, false
		if data.Len() > 0 {
			allowed, terminal = s.inspectModelEvent(turn, proofID, data.String())
		}
		if !allowed {
			// 在下游收到工具 item 之前断开。产品试点只允许文本和推理项。
			return
		}
		// Codex 可以在上一响应的完成事件到达时立刻启动同轮的下一次推理。
		if terminal {
			release()
			released = true
		}
		if _, err := io.WriteString(w, block.String()); err != nil || controller.Flush() != nil {
			return
		}
		if released {
			return
		}
		block.Reset()
		data.Reset()
	}
}

type cliModelOutputItem struct {
	Type string `json:"type"`
}

func (s *CLISession) inspectModelEvent(turn *cliTurnState, proofID, data string) (allowed, terminal bool) {
	if strings.TrimSpace(data) == "[DONE]" {
		return true, true
	}
	var event struct {
		Type     string             `json:"type"`
		Item     cliModelOutputItem `json:"item"`
		Response struct {
			ID     string               `json:"id"`
			Status string               `json:"status"`
			Output []cliModelOutputItem `json:"output"`
			Usage  struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(data), &event) != nil {
		return false, false
	}
	switch event.Type {
	case "response.output_item.added", "response.output_item.done":
		return allowedCLIModelItem(event.Item), false
	case "response.created", "response.in_progress", "response.completed", "response.failed", "response.incomplete":
		for _, output := range event.Response.Output {
			if !allowedCLIModelItem(output) {
				return false, false
			}
		}
		if event.Type == "response.completed" && event.Response.Status == "completed" && proofID != "" &&
			cliID.MatchString(event.Response.ID) && event.Response.Usage.InputTokens > 0 && event.Response.Usage.OutputTokens > 0 {
			s.mu.Lock()
			if s.active == turn && !s.lost && !s.closed && turn.proof != nil && turn.proof.MessageID == proofID {
				delivery := *turn.proof
				delivery.ModelResponseID = event.Response.ID
				s.saveDelivery(delivery)
			}
			s.mu.Unlock()
		}
		return true, event.Type == "response.completed" || event.Type == "response.failed" || event.Type == "response.incomplete"
	case "response.output_text.delta", "response.output_text.done",
		"response.content_part.added", "response.content_part.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
		"response.reasoning_text.delta", "response.reasoning_text.done", "error":
		return true, false
	default:
		return false, false
	}
}

func allowedCLIModelItem(item cliModelOutputItem) bool {
	return item.Type == "message" || item.Type == "reasoning"
}
