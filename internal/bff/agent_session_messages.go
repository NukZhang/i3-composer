package bff

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type agentSessionProject struct {
	id       string
	authors  map[string]bool
	auditors map[string]bool
}

type agentSessionMessageInput struct {
	ID             string `json:"messageId"`
	Mode           string `json:"mode"`
	Text           string `json:"text"`
	ExpectedTurnID string `json:"expectedTurnId"`
}

// ConfigureAgentSessionProject 加载可信试点的服务端授权。项目列表和加入记录不授予对话权限。
func (s *Server) ConfigureAgentSessionProject(path string) error {
	if s.agentSessions == nil {
		return errors.New("项目会话依赖可信会话网关")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const maxConfigBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxConfigBytes {
		return errors.New("试点项目授权配置过大")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var config struct {
		ProjectID string   `json:"projectId"`
		Authors   []string `json:"authors"`
		Auditors  []string `json:"auditors"`
	}
	if dec.Decode(&config) != nil || dec.Decode(new(json.RawMessage)) != io.EOF ||
		strings.TrimSpace(config.ProjectID) == "" || strings.TrimSpace(config.ProjectID) != config.ProjectID || len(config.Authors) == 0 {
		return errors.New("试点需要一个项目及至少一位已授权主体")
	}
	project := &agentSessionProject{id: config.ProjectID, authors: map[string]bool{}, auditors: map[string]bool{}}
	for _, entry := range []struct {
		principals []string
		allowed    map[string]bool
	}{{config.Authors, project.authors}, {config.Auditors, project.auditors}} {
		for _, principal := range entry.principals {
			if !sessionPrincipal.MatchString(principal) {
				return errors.New("试点主体标识不符合可信网关约定")
			}
			entry.allowed[artifacts.DigestOf([]byte(principal))] = true
		}
	}
	s.agentSessions.project = project
	return nil
}

func (s *Server) registerAgentSessionMessageRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/projects/{id}/goals", s.wrap(s.createAgentSessionGoal))
	m.HandleFunc("POST /api/dispatches/{id}/messages", s.wrap(s.postAgentSessionMessage))
	m.HandleFunc("GET /api/sessions/{id}/events", s.wrap(s.getAgentSessionEvents))
	// 拍板（ISS-10）：发起、落人工结论、读列表。
	s.registerDecisionRoutes(m)
}

func (s *Server) authorizeBoundSession(view store.SessionView, principal string, role Role, act Act) error {
	project := s.agentSessions.project
	if project == nil || view.Session.Binding == nil || view.Session.Binding.ProjectID != project.id ||
		view.Session.AgentID != agentexec.SuperAgentID || view.OwnerDigest != principal {
		return ErrForbidden
	}
	if project.allows(principal, role, act) {
		return nil
	}
	return ErrForbidden
}

func (p *agentSessionProject) allows(principal string, role Role, act Act) bool {
	// DA/SA 沿用项目审计名单。Decision 结论单独开放，消息和私有转录仍按原权限处理。
	return p.canAuthor(principal, role) ||
		((act == ActSessionRead || act == ActDecide) && (role == RoleDA || role == RoleSA) && p.auditors[principal])
}

func (p *agentSessionProject) canAuthor(principal string, role Role) bool {
	return (role == RoleBA || role == RolePA) && p.authors[principal]
}

func (s *Server) sessionProjectStatus(ctx context.Context, id string) (exists, active bool, err error) {
	projects, err := s.loadProjects(ctx)
	if err != nil {
		return false, false, err
	}
	for _, p := range projects.Projects {
		if p.ID == id {
			return true, !p.Archived, nil
		}
	}
	return false, false, nil
}

func (s *Server) createAgentSessionGoal(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	project := s.agentSessions.project
	if project == nil || c.ItemID != project.id || !project.canAuthor(principal, c.Role) {
		return ErrForbidden
	}
	var in struct {
		RequestID string `json:"requestId"`
	}
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if !turnIDPattern.MatchString(in.RequestID) {
		return errBadRequest
	}
	// 同一位作者重试创建时可重新找到同一个私有账本，无需写入另一条绑定索引。
	key, err := json.Marshal([]string{"session-goal/v1", project.id, principal, in.RequestID})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(key)
	id := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])
	ctx := r.Context()
	binding := domain.CoordinatorSessionBinding(project.id, id)
	facts, err := s.Log.Load(ctx, store.SessionLedger(id))
	if err != nil {
		return err
	}
	if len(facts) != 0 {
		return s.writeAgentSessionGoal(w, id, facts, principal, c.Role, http.StatusOK)
	}
	exists, active, err := s.sessionProjectStatus(ctx, project.id)
	if err != nil {
		return err
	}
	if !exists {
		return errNotFound
	}
	if !active {
		writeSessionProblem(w, http.StatusConflict, "SESSION_PROJECT_ARCHIVED", "项目已归档")
		return nil
	}
	if err := s.indexAgentSession(ctx, id); err != nil {
		return err
	}
	created := store.SessionCreated{ID: id, AgentID: agentexec.SuperAgentID,
		DraftVersion: s.agentSessions.projectVersion(), OwnerDigest: principal}
	_, err = s.Log.AppendOp(ctx, store.SessionLedger(id), "goal/create", store.FactSessionBound, c.Role.String(), binding,
		store.AppendCondition{AfterSeq: 0, Before: []store.PendingFact{{Type: store.FactSessionCreated, Payload: created}}})
	if err != nil && !errors.Is(err, store.ErrSnapshotChanged) {
		return err
	}
	facts, err = s.Log.Load(ctx, store.SessionLedger(id))
	if err != nil {
		return err
	}
	return s.writeAgentSessionGoal(w, id, facts, principal, c.Role, http.StatusCreated)
}

func (s *Server) writeAgentSessionGoal(w http.ResponseWriter, id string, facts []store.Fact, principal string, role Role, status int) error {
	view, err := store.ProjectSession(id, facts)
	if err != nil {
		return err
	}
	if err := s.authorizeBoundSession(view, principal, role, ActSessionSend); err != nil {
		return err
	}
	writeJSON(w, status, view.Session)
	return nil
}

func indexedAgentSessionIDs(facts []store.Fact) ([]string, error) {
	ids := make([]string, 0, len(facts))
	seen := make(map[string]bool, len(facts))
	for _, f := range facts {
		var entry store.SessionIndexed
		if f.Type != store.FactSessionIndexed || json.Unmarshal(f.Payload, &entry) != nil ||
			!sessionIDPattern.MatchString(entry.SessionID) || seen[entry.SessionID] {
			return nil, errors.New("试点会话索引损坏")
		}
		ids = append(ids, entry.SessionID)
		seen[entry.SessionID] = true
	}
	return ids, nil
}

func (s *Server) indexAgentSession(ctx context.Context, id string) error {
	for {
		facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
		if err != nil {
			return err
		}
		ids, err := indexedAgentSessionIDs(facts)
		if err != nil {
			return err
		}
		for _, indexed := range ids {
			if indexed == id {
				return nil
			}
		}
		// 先写可重放的查找索引。中断后可能有只有索引的条目，后台会等待绑定原子提交。
		_, err = s.Log.AppendOp(ctx, store.SessionPilotIndex, "session/"+id, store.FactSessionIndexed, agentexec.SuperAgentID,
			store.SessionIndexed{SessionID: id}, store.AppendCondition{AfterSeq: len(facts)})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
}

func writeSessionProblem(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "error": message})
}

func (s *Server) postAgentSessionMessage(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	if project := s.agentSessions.project; project == nil || !project.canAuthor(principal, c.Role) {
		return ErrForbidden
	}
	id, coordinator := strings.CutPrefix(c.ItemID, "super-")
	if !coordinator {
		return ErrForbidden
	}
	view, err := s.readAgentSession(r, id)
	if err != nil {
		return err
	}
	if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
		return err
	}
	var in agentSessionMessageInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if in.Mode == "" {
		in.Mode = "queue"
	}
	if !turnIDPattern.MatchString(in.ID) || strings.TrimSpace(in.Text) == "" ||
		(in.Mode != "queue" && in.Mode != "steer") || (in.Mode == "queue" && in.ExpectedTurnID != "") ||
		(in.ExpectedTurnID != "" && !turnIDPattern.MatchString(in.ExpectedTurnID)) {
		return errBadRequest
	}
	if len(in.Text) > maxSessionInput {
		return errTooLarge
	}
	ctx := r.Context()
	ref := store.SessionTranscriptRef{Digest: artifacts.DigestOf([]byte(in.Text)), Bytes: int64(len(in.Text))}
	if in.Mode == "steer" {
		return s.postAgentSessionSteer(w, r, c.Role, view, in, ref)
	}
	if view.FindSteer(in.ID) != nil {
		writeSessionProblem(w, http.StatusConflict, "SESSION_MESSAGE_ID_CONFLICT", "同一消息标识已用于插话")
		return nil
	}
	if existing := view.FindMessage(in.ID); existing != nil {
		s.writeSessionMessageReceipt(w, view, *existing, ref)
		return nil
	}
	if view.Session.DraftVersion != s.agentSessions.projectVersion() {
		writeSessionProblem(w, http.StatusConflict, "SESSION_DRAFT_CHANGED", "会话绑定的草稿版本不可用")
		return nil
	}
	if len(view.Messages)+len(view.Steers) >= maxSessionTurns {
		return errTooLarge
	}
	_, active, err := s.sessionProjectStatus(ctx, view.Session.Binding.ProjectID)
	if err != nil {
		return err
	}
	if !active {
		writeSessionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
		return nil
	}
	if _, _, err := s.agentSessions.transcripts.PutVerified([]byte(in.Text)); err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	message := store.SessionMessage{ID: in.ID, Mode: "queue", Ref: ref}
	for {
		_, err := s.Log.AppendOp(ctx, store.SessionLedger(id), "message/"+in.ID, store.FactSessionMessagePosted, c.Role.String(), message,
			store.AppendCondition{AfterSeq: view.Seq})
		if err != nil && !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
		view, err = s.readAgentSession(r, id)
		if err != nil {
			return err
		}
		if existing := view.FindMessage(in.ID); existing != nil {
			s.writeSessionMessageReceipt(w, view, *existing, ref)
			return nil
		}
		if view.FindSteer(in.ID) != nil {
			writeSessionProblem(w, http.StatusConflict, "SESSION_MESSAGE_ID_CONFLICT", "同一消息标识已用于插话")
			return nil
		}
		if len(view.Messages)+len(view.Steers) >= maxSessionTurns {
			return errTooLarge
		}
	}
}

func (s *Server) writeSessionMessageReceipt(w http.ResponseWriter, view store.SessionView, message store.SessionMessageRecord, ref store.SessionTranscriptRef) {
	if message.Ref != ref {
		writeSessionProblem(w, http.StatusConflict, "SESSION_MESSAGE_ID_CONFLICT", "同一消息标识已用于其他输入")
		return
	}
	if _, err := s.sessionMessageText(ref); err != nil {
		sessionEvidenceUnavailable(w)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{
		"messageId": message.ID, "mode": message.Mode, "state": "queued", "sessionId": view.Session.ID, "dispatchId": view.Session.Binding.DispatchID,
	})
}

type sessionEventPageRow struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	At        string            `json:"at"`
	MessageID string            `json:"messageId,omitempty"`
	TurnID    string            `json:"turnId,omitempty"`
	Data      map[string]string `json:"data"`
	Unknown   bool              `json:"unknown,omitempty"`
}

func sessionEventCursor(id string, seq int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("v1/" + id + "/" + strconv.Itoa(seq)))
}

func sessionEventAfter(value, id string, head int) (int, error) {
	if value == "" {
		return 0, nil
	}
	if len(value) > 128 {
		return 0, errBadRequest
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return 0, errBadRequest
	}
	pos, match := strings.CutPrefix(string(decoded), "v1/"+id+"/")
	seq, err := strconv.Atoi(pos)
	if !match || err != nil || seq < 0 || seq > head || sessionEventCursor(id, seq) != value {
		return 0, errBadRequest
	}
	return seq, nil
}

func (s *Server) getAgentSessionEvents(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	view, err := s.readableAgentSession(w, r, c)
	if err != nil {
		return err
	}
	if view.Session.Binding == nil {
		return errNotFound
	}
	query := r.URL.Query()
	after, err := sessionEventAfter(query.Get("after"), view.Session.ID, view.Seq)
	if err != nil {
		return err
	}
	limit := 50
	if raw := query.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			return errBadRequest
		}
	}
	showText := c.Role == RoleBA || c.Role == RolePA
	rows := make([]sessionEventPageRow, 0, limit)
	hasMore := false
	for _, event := range view.Events {
		if event.Seq <= after {
			continue
		}
		if len(rows) == limit {
			hasMore = true
			break
		}
		row, err := s.sessionEventRow(view.Session.ID, event, showText)
		if errors.Is(err, errSessionEvidence) {
			sessionEvidenceUnavailable(w)
			return nil
		}
		if err != nil {
			return err
		}
		rows = append(rows, row)
		after = event.Seq
	}
	modes := []string{}
	capabilities := map[string]any{"sendModes": modes}
	if showText && len(view.Messages)+len(view.Steers) < maxSessionTurns && view.Session.DraftVersion == s.agentSessions.projectVersion() {
		_, active, err := s.sessionProjectStatus(r.Context(), view.Session.Binding.ProjectID)
		if err != nil {
			return err
		}
		if active {
			modes = append(modes, "queue")
			if _, ok := s.agentSessions.executor.(ProjectSessionSteerer); ok && s.agentSessions.runtimeIsActive(view.Session.ID, view.Runtime) {
				modes = append(modes, "steer")
			}
		}
	}
	capabilities["sendModes"] = modes
	if _, ok := s.agentSessions.executor.(ProjectSessionSteerer); !ok {
		capabilities["steerUnavailable"] = "SESSION_STEER_UNAVAILABLE"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId": view.Session.ID, "dispatchId": view.Session.Binding.DispatchID, "activeTurnId": view.Active,
		"capabilities": capabilities,
		"events":       rows, "nextCursor": sessionEventCursor(view.Session.ID, after), "hasMore": hasMore,
	})
	return nil
}

func (s *Server) sessionEventRow(id string, event store.SessionEventRecord, showText bool) (sessionEventPageRow, error) {
	row := sessionEventPageRow{ID: sessionEventCursor(id, event.Seq), Type: event.Kind, At: event.At,
		MessageID: event.MessageID, Data: map[string]string{}, Unknown: event.Unknown}
	if event.State != "queued" {
		row.TurnID = event.MessageID
	}
	if event.TurnID != "" {
		row.TurnID = event.TurnID
	}
	switch event.Kind {
	case "text":
		row.Data["speaker"], row.Data["state"] = event.Speaker, event.State
		if showText && event.Speaker == "human" {
			text, err := s.sessionMessageText(event.Ref)
			if err != nil {
				return row, err
			}
			row.Data["text"] = text
		}
		if showText && event.Speaker == "superagent" {
			turn, err := s.sessionTranscript(event.Ref)
			if err != nil {
				return row, err
			}
			row.Data["text"] = turn.Reply
		}
	case "progress":
		row.Data["state"] = event.State
	case "error":
		row.Data["code"] = event.Code
	case "tool":
		row.Data["evidenceId"], row.Data["name"], row.Data["state"] = event.Evidence.ID, event.Evidence.Name, event.Evidence.State
	case "artifact":
		row.Data["artifactId"], row.Data["kind"], row.Data["digest"] = event.Evidence.ID, event.Evidence.Name, event.Evidence.Digest
	case "decision":
		row.Data["decisionId"], row.Data["level"], row.Data["state"] = event.Evidence.ID, event.Evidence.Level, event.Evidence.State
	default:
		return row, errors.New("未知的会话事件类型")
	}
	return row, nil
}

func (s *Server) sessionMessageText(ref store.SessionTranscriptRef) (string, error) {
	if ref.Bytes < 1 || ref.Bytes > maxSessionInput {
		return "", errSessionEvidence
	}
	text, err := s.agentSessions.transcripts.GetSized(ref.Digest, ref.Bytes)
	if err != nil || int64(len(text)) != ref.Bytes || strings.TrimSpace(string(text)) == "" {
		return "", errSessionEvidence
	}
	return string(text), nil
}
