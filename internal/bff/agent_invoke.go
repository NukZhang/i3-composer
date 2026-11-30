package bff

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 专用审计账本使用交付单元 ID 无法占用的键。
const agentInvocationsLog = "@agent-invocations"

type agentInvocation struct {
	AgentID    string `json:"agentId"`
	Bucket     int    `json:"bucket"`
	Rollout    int    `json:"rollout"`
	PolicySeq  int    `json:"policySeq,omitempty"`
	PublishSeq int    `json:"publishSeq,omitempty"`
	Version    string `json:"version,omitempty"`
	Digest     string `json:"digest,omitempty"`
	Route      string `json:"route"`
	Code       string `json:"code,omitempty"`
}

func agentBucket(scope, agent, session string) int {
	// 长度前缀分隔每个值，配置密钥轮换不改变同一会话的桶号。
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%d:%s%d:%s", len(scope), scope, len(agent), agent, len(session), session)
	return int(binary.BigEndian.Uint64(h.Sum(nil)) % 100)
}

func chooseAgentRelease(traffic store.AgentTraffic, decision *agentInvocation) *store.AgentPublication {
	candidate := traffic.Candidate
	selected := traffic.Previous
	if candidate != nil && decision.Bucket < traffic.Percent && (candidate.Runnable || selected == nil) {
		selected = candidate
	}
	decision.Route = "unrouted"
	switch {
	case selected == nil && candidate == nil:
		decision.Code = "AGENT_NOT_PUBLISHED"
	case selected == nil:
		decision.PublishSeq = candidate.PublishSeq
		decision.Code = "AGENT_NOT_IN_ROLLOUT"
	default:
		decision.PublishSeq, decision.Version, decision.Digest = selected.PublishSeq, selected.Version, selected.Digest
		if selected.Definition == nil {
			decision.Code = "AGENT_RELEASE_UNAVAILABLE"
		} else if selected == candidate {
			decision.Route = "canary"
		} else {
			decision.Route = "previous"
		}
	}
	return selected
}

// 服务端只持有摘要，构建、测试及部署进程不会从环境中继承原始服务凭据。
func agentInvokeVerifier(encoded string) []byte {
	sum, err := hex.DecodeString(encoded)
	if err != nil || len(sum) != sha256.Size {
		return nil
	}
	return sum
}

func (s *Server) agentCaller(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	actual := sha256.Sum256([]byte(token))
	return ok && strings.EqualFold(scheme, "Bearer") &&
		subtle.ConstantTimeCompare(actual[:], s.agentInvokeDigest) == 1
}

func (s *Server) agentInvoke(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if len(s.agentInvokeDigest) == 0 || s.Exec == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "AGENT_INVOKE_UNAVAILABLE"})
		return nil
	}
	if !s.agentCaller(r) {
		return ErrForbidden
	}

	var input struct {
		SessionID string         `json:"sessionId"`
		Input     map[string]any `json:"input"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return fmt.Errorf("%w：调用需要 sessionId 与 input 对象：%v", errBadRequest, err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return fmt.Errorf("%w：调用需要一个 JSON 对象", errBadRequest)
	}
	input.SessionID = strings.TrimSpace(input.SessionID)
	if input.SessionID == "" || len(input.SessionID) > 256 {
		return fmt.Errorf("%w：sessionId 需为 1 到 256 字节", errBadRequest)
	}

	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	if av.Agents[c.ItemID] == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	traffic := av.Traffic[c.ItemID]
	decision := agentInvocation{
		AgentID: c.ItemID, Bucket: agentBucket(s.Log.Prefix(), c.ItemID, input.SessionID),
		Rollout: traffic.Percent, PolicySeq: traffic.PolicySeq,
	}
	selected := chooseAgentRelease(traffic, &decision)
	// 调用事实与发布控制分账。调用使用已读取的发布快照，policySeq 可核对当时的档位。
	// 先落分流事实再执行。账本不可用时，调用方不会收到未经记录的 Agent 结果。
	fact, err := s.Log.Append(r.Context(), agentInvocationsLog, store.FactAgentInvocation, "agent-caller", decision)
	if err != nil {
		return err
	}
	response := struct {
		agentInvocation
		DecisionSeq int            `json:"decisionSeq"`
		Fallback    string         `json:"fallback,omitempty"`
		Output      map[string]any `json:"output,omitempty"`
		Escalated   bool           `json:"escalated,omitempty"`
	}{agentInvocation: decision, DecisionSeq: fact.Seq}
	if decision.Code != "" {
		response.Fallback = "caller"
		writeJSON(w, http.StatusConflict, response)
		return nil
	}
	if input.Input == nil {
		input.Input = map[string]any{}
	}
	// 分流和执行共享同一个会话标识，调用体中的嵌套字段不能覆盖它。
	input.Input["sessionId"] = input.SessionID
	run, err := s.Exec.Execute(r.Context(), selected.Definition, input.Input)
	if err != nil || len(run.Blocked()) != 0 {
		response.Code = "AGENT_EXECUTION_FAILED"
		writeJSON(w, http.StatusUnprocessableEntity, response)
		return nil
	}
	response.Output, response.Escalated = run.Output, run.Escalated
	writeJSON(w, http.StatusOK, response)
	return nil
}
