package bff

import (
	"context"
	"crypto/rand"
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
	ID             string                     `json:"messageId"`
	Mode           string                     `json:"mode"`
	Text           string                     `json:"text"`
	ExpectedTurnID string                     `json:"expectedTurnId"`
	PageContext    *domain.SessionPageContext `json:"pageContext,omitempty"`
	// Attachments 是随消息提交的文本附件（Gitee #IL2D3O）；Model 是本轮覆盖模型（Gitee #IL2D3K）。
	Attachments []sessionAttachmentInput `json:"attachments,omitempty"`
	Model       string                   `json:"model,omitempty"`
}

// sessionAttachmentInput 只收文本类附件：name / mime / text。图片、HTML 与二进制不走会话，
// 图片留给原型导入通道。
type sessionAttachmentInput struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Text string `json:"text"`
}

// ConfigureAgentSessionProject 加载可信试点的服务端授权。项目列表和加入记录不授予对话权限。
// 配置了授权文件的部署保持试点语义：只有文件里的唯一项目与其作者/审计主体可操作会话。
func (s *Server) ConfigureAgentSessionProject(path string) error {
	if s.agentSessions == nil {
		return errors.New("项目会话依赖可信会话网关")
	}
	// 先读完并校验文件再改状态：配置无效时不能把演示模式一并撤掉，
	// 否则启动失败以外还会静默改变本来已生效的权限。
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
	// 配置了授权文件即恢复试点语义：名单校验优先于演示模式的默认放开。
	// 两个入口在启动时互斥调用，这里显式清掉 demo，避免配置被重复加载时留下两种状态。
	s.agentSessions.project = project
	s.agentSessions.demo = false
	return nil
}

func (s *Server) registerAgentSessionMessageRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/sessions", s.wrap(s.listAgentSessions))
	m.HandleFunc("POST /api/sessions/{id}/messages", s.wrap(s.postAgentSessionDirectMessage))
	m.HandleFunc("POST /api/sessions/{id}/cancel", s.wrap(s.cancelAgentSession))
	m.HandleFunc("POST /api/projects/{id}/goals", s.wrap(s.createAgentSessionGoal))
	m.HandleFunc("POST /api/dispatches/{id}/messages", s.wrap(s.postAgentSessionMessage))
	m.HandleFunc("GET /api/sessions/{id}/events", s.wrap(s.getAgentSessionEvents))
	// 拍板（ISS-10）：发起、落人工结论、读列表。
	s.registerDecisionRoutes(m)
}

func (s *Server) authorizeBoundSession(view store.SessionView, principal string, role Role, act Act) error {
	if s.agentSessions == nil || view.Session.Binding == nil || view.Session.AgentID != agentexec.SuperAgentID {
		return ErrForbidden
	}
	if s.agentSessions.native {
		if role.Valid() {
			return nil
		}
		return ErrForbidden
	}
	// 演示模式不按授权文件的唯一项目收窄，但仍要求两位一致：会话所有者本人，
	// 且绑定项目属于本部署的会话范围。私有转录的主体归属不因放开名单而放松。
	if view.OwnerDigest != principal || !s.agentSessions.permitsProject(view.Session.Binding.ProjectID) {
		return ErrForbidden
	}
	if s.agentSessions.authorizeProject(principal, role, act) {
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
	projectID := c.ItemID
	if !s.agentSessions.openToWorkbench() {
		project := s.agentSessions.project
		if project == nil || c.ItemID != project.id || !project.canAuthor(principal, c.Role) {
			return ErrForbidden
		}
		projectID = project.id
	} else if !s.agentSessions.authorizeProject(principal, c.Role, ActSessionSend) {
		// 演示模式不再核对名单，但仍要求角色是本部署认可的四角色之一；
		// 项目是否已登记、是否归档在下方统一按账本判定。
		return ErrForbidden
	}
	if !s.agentSessions.native {
		// 演示沿用试点入口：请求体只要稳定的 requestId，标题与自由项目由原生模式提供。
		var in struct {
			RequestID string `json:"requestId"`
		}
		if err := decodeAgentSessionBody(w, r, &in); err != nil {
			return err
		}
		if !turnIDPattern.MatchString(in.RequestID) {
			return errBadRequest
		}
		return s.createBoundProjectSession(w, r, c, principal, projectID, in.RequestID, "")
	}
	var in struct {
		RequestID string `json:"requestId,omitempty"`
		Title     string `json:"title,omitempty"`
	}
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	in.RequestID = strings.TrimSpace(in.RequestID)
	in.Title = strings.TrimSpace(in.Title)
	if len([]rune(in.Title)) > 120 {
		return errBadRequest
	}
	if in.RequestID != "" && !turnIDPattern.MatchString(in.RequestID) {
		return errBadRequest
	}
	if in.RequestID == "" {
		in.RequestID = rand.Text()
	}
	return s.createBoundProjectSession(w, r, c, principal, c.ItemID, in.RequestID, in.Title)
}

func (s *Server) createBoundProjectSession(w http.ResponseWriter, r *http.Request, c reqCtx, principal, projectID, requestID, title string) error {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(projectID) != projectID {
		return errBadRequest
	}
	if requestID == "" {
		requestID = rand.Text()
	}
	// 同一位作者重试创建时可重新找到同一个私有账本，无需写入另一条绑定索引。
	key, err := json.Marshal([]string{"session-goal/v1", projectID, principal, requestID})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(key)
	id := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])
	ctx := r.Context()
	binding := domain.CoordinatorSessionBinding(projectID, id)
	facts, err := s.Log.Load(ctx, store.SessionLedger(id))
	if err != nil {
		return err
	}
	if len(facts) != 0 {
		return s.writeAgentSessionGoal(w, id, facts, principal, c.Role, http.StatusOK)
	}
	exists, active, err := s.sessionProjectStatus(ctx, projectID)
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
		DraftVersion: s.agentSessions.projectVersion(), OwnerDigest: principal, Title: title}
	_, err = s.Log.AppendOp(ctx, store.SessionLedger(id), "goal/create", store.FactSessionBound, c.Role.String(), binding,
		store.AppendCondition{AfterSeq: 0, Before: []store.PendingFact{{Type: store.FactSessionCreated, Payload: created}}})
	if err != nil && !errors.Is(err, store.ErrSnapshotChanged) {
		return err
	}
	facts, err = s.Log.Load(ctx, store.SessionLedger(id))
	if err != nil {
		return err
	}
	s.notifyNativeSession(id, projectID, store.FactSessionCreated, map[string]any{
		"actor": c.Role.String(), "goalId": binding.GoalID,
	})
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
	purged := make(map[string]bool)
	for _, f := range facts {
		switch f.Type {
		case store.FactSessionIndexed:
			var entry store.SessionIndexed
			if json.Unmarshal(f.Payload, &entry) != nil ||
				!sessionIDPattern.MatchString(entry.SessionID) || seen[entry.SessionID] {
				return nil, errors.New("试点会话索引损坏")
			}
			ids = append(ids, entry.SessionID)
			seen[entry.SessionID] = true
		case store.FactSessionPurged:
			var entry store.SessionPurged
			if json.Unmarshal(f.Payload, &entry) != nil || !sessionIDPattern.MatchString(entry.SessionID) {
				return nil, errors.New("试点会话索引损坏")
			}
			purged[entry.SessionID] = true
		default:
			return nil, errors.New("试点会话索引损坏")
		}
	}
	if len(purged) == 0 {
		return ids, nil
	}
	alive := make([]string, 0, len(ids))
	for _, id := range ids {
		if !purged[id] {
			alive = append(alive, id)
		}
	}
	return alive, nil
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
	// 会话私有不按派发号放开：演示模式仍只允许本人会话，项目状态由入队时按绑定核对。
	if !s.agentSessions.authorizeProject(principal, c.Role, ActSessionSend) {
		return ErrForbidden
	}
	id, coordinator := strings.CutPrefix(c.ItemID, "super-")
	if !coordinator {
		return ErrForbidden
	}
	return s.enqueueAgentSessionMessage(w, r, c, principal, id)
}

func (s *Server) postAgentSessionDirectMessage(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	if !s.agentSessions.authorizeProject(principal, c.Role, ActSessionSend) {
		return ErrForbidden
	}
	return s.enqueueAgentSessionMessage(w, r, c, principal, c.ItemID)
}

func (s *Server) enqueueAgentSessionMessage(w http.ResponseWriter, r *http.Request, c reqCtx, principal, id string) error {
	view, err := s.readAgentSession(r, id)
	if err != nil {
		return err
	}
	if view.Session.Binding != nil {
		if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
			return err
		}
	} else if !s.sessionAllowsAgentTurn(r.Context(), view) || (!s.agentSessions.native && view.OwnerDigest != principal) {
		// 无项目绑定的会话（含指定具体 Agent 的会话，Gitee #IL2RJ3）不再只认 SuperAgent：
		// 原生模式按签名角色放行，其余模式仍要求会话所有者本人。当事人不可对话时同样拒绝。
		return ErrForbidden
	}
	var in agentSessionMessageInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	pageCtx, err := sanitizePageContext(in.PageContext)
	if err != nil {
		return err
	}
	if in.Mode == "" {
		in.Mode = "queue"
	}
	if s.agentSessions.native && in.ID == "" {
		in.ID = rand.Text()
	}
	if !turnIDPattern.MatchString(in.ID) || strings.TrimSpace(in.Text) == "" ||
		(in.Mode != "queue" && in.Mode != "steer") || (in.Mode == "queue" && in.ExpectedTurnID != "") ||
		(in.ExpectedTurnID != "" && !turnIDPattern.MatchString(in.ExpectedTurnID)) {
		return errBadRequest
	}
	if len(in.Text) > maxSessionInput {
		return errTooLarge
	}
	// 模型与附件都在任何事实落账之前校验：被拒的请求不改会话账本（Gitee #IL2D3K / #IL2D3O）。
	model, err := s.sessionRequestModel(in.Model)
	if err != nil {
		return err
	}
	attachments, err := validateSessionAttachments(in.Attachments)
	if err != nil {
		return err
	}
	ctx := r.Context()
	ref := store.SessionTranscriptRef{Digest: artifacts.DigestOf([]byte(in.Text)), Bytes: int64(len(in.Text))}
	if in.Mode == "steer" {
		if view.Session.Binding == nil {
			writeSessionProblem(w, http.StatusNotImplemented, "SESSION_STEER_UNAVAILABLE", "当前执行器不支持同轮插话")
			return nil
		}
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
	if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion() {
		writeSessionProblem(w, http.StatusConflict, "SESSION_DRAFT_CHANGED", "会话绑定的草稿版本不可用")
		return nil
	}
	if len(view.Messages)+len(view.Steers) >= maxSessionTurns {
		return errTooLarge
	}
	projectID := ""
	if view.Session.Binding != nil {
		projectID = view.Session.Binding.ProjectID
		_, active, err := s.sessionProjectStatus(ctx, projectID)
		if err != nil {
			return err
		}
		if !active {
			writeSessionProblem(w, http.StatusConflict, "SESSION_PROJECT_INACTIVE", "项目暂不可用")
			return nil
		}
	}
	if _, _, err := s.agentSessions.transcripts.PutVerified([]byte(in.Text)); err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	// 附件正文逐份落到同一私有转录目录，账本只记引用；写失败则整条消息不入账。
	attachments, err = s.storeSessionAttachments(attachments)
	if err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	message := store.SessionMessage{ID: in.ID, Mode: "queue", Ref: ref, PageContext: pageCtx,
		Attachments: sessionAttachmentRefs(attachments), Model: model}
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
			s.agentSessions.wake()
			s.notifyNativeSession(id, projectID, store.FactSessionMessagePosted, map[string]any{
				"messageId": in.ID, "actor": c.Role.String(),
			})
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
	receipt := map[string]string{
		"messageId": message.ID, "mode": message.Mode, "state": "queued", "sessionId": view.Session.ID,
	}
	if view.Session.Binding != nil {
		receipt["dispatchId"] = view.Session.Binding.DispatchID
	}
	writeJSON(w, http.StatusAccepted, receipt)
}

type sessionEventPageRow struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	At        string            `json:"at"`
	MessageID string            `json:"messageId,omitempty"`
	TurnID    string            `json:"turnId,omitempty"`
	Data      map[string]string `json:"data"`
	// Attachments 是随这条消息提交的附件元数据（Gitee #IL2D3O）：只有文件名、类型与大小。
	Attachments   []sessionAttachmentRow  `json:"attachments,omitempty"`
	Kind          string                  `json:"kind,omitempty"`
	Summary       string                  `json:"summary,omitempty"`
	ToolName      string                  `json:"toolName,omitempty"`
	Status        string                  `json:"status,omitempty"`
	NavTarget     *store.SessionNavTarget `json:"navTarget,omitempty"`
	ActionKind    string                  `json:"actionKind,omitempty"`
	ActionPayload json.RawMessage         `json:"actionPayload,omitempty"`
	Meta          map[string]any          `json:"meta,omitempty"`
	Unknown       bool                    `json:"unknown,omitempty"`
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
	if !s.agentSessions.native && view.Session.Binding == nil {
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
	// 演示模式与原生模式一样：会话私有账本只给能读它的人，四种签名角色均可读正文。
	showText := s.agentSessions.openToWorkbench() || c.Role == RoleBA || c.Role == RolePA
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
	versionOK := !s.agentSessions.enforcesDraftVersion() || view.Session.DraftVersion == s.agentSessions.projectVersion()
	if showText && len(view.Messages)+len(view.Steers) < maxSessionTurns && versionOK {
		active := true
		if view.Session.Binding != nil {
			_, active, err = s.sessionProjectStatus(r.Context(), view.Session.Binding.ProjectID)
			if err != nil {
				return err
			}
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
	dispatchID := ""
	if view.Session.Binding != nil {
		dispatchID = view.Session.Binding.DispatchID
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId": view.Session.ID, "dispatchId": dispatchID, "activeTurnId": view.Active,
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
		// 系统消息的出处（Gitee #IL4912）：决策结论与流水线终态共用 speaker=system，
		// 页面按这个值选标题。人发的消息没有出处，不下发空字段。
		if event.SystemKind != "" {
			row.Data["systemKind"] = event.SystemKind
		}
		// 系统消息（决策结论，Gitee #IL41ZH）与人的消息一样是纯文本转录，按同一套权限与
		// 缺失处理读回正文。它不冒充人发的：speaker 仍是 system，页面据此走既有系统/弱化样式。
		if showText && (event.Speaker == "human" || event.Speaker == "system") {
			text, err := s.sessionMessageText(event.Ref)
			if err != nil {
				// 原生模式下旧轮次转录文件缺失时返回占位正文并保留事件元数据与周边证据/决策卡；
				// 外部受信网关模式继续返回 errSessionEvidence 触发严格 503（#IL27G6）。
				if s.agentSessions.isNativeMode() && errors.Is(err, errSessionEvidence) {
					row.Data["text"] = missingNativeTranscriptText
					row.Unknown = true
				} else {
					return row, err
				}
			} else {
				row.Data["text"] = text
			}
		}
		// 附件下发文件名、大小与回读用的 digest（Gitee #IL2D3O）：正文留在私有转录目录，
		// 「查看」按这个 digest 走 /api/sessions/{id}/attachments/{name} 回读，事件时间线不搬正文。
		if attachments := sessionAttachmentRows(event.Attachments); len(attachments) > 0 {
			row.Attachments = attachments
		}
		if showText && event.Speaker == "superagent" {
			turn, err := s.sessionTranscript(event.Ref)
			if err != nil {
				if s.agentSessions.isNativeMode() && errors.Is(err, errSessionEvidence) {
					row.Data["text"] = missingNativeTranscriptText
					row.Unknown = true
				} else {
					return row, err
				}
			} else {
				row.Data["text"] = turn.Reply
				if turn.Model != "" {
					row.Data["model"] = turn.Model
				}
				if turn.Revision != "" {
					row.Data["revision"] = turn.Revision
				}
			}
		}
	case "progress":
		row.Data["state"] = event.State
	case "error":
		row.Data["code"] = event.Code
	case "tool":
		row.Kind = "tool"
		row.Data["evidenceId"], row.Data["name"], row.Data["state"] = event.Evidence.ID, event.Evidence.Name, event.Evidence.State
		applyEvidenceRowMeta(&row, event.Evidence)
	case "artifact":
		row.Kind = "artifact"
		row.Data["artifactId"], row.Data["kind"], row.Data["digest"] = event.Evidence.ID, event.Evidence.Name, event.Evidence.Digest
		applyEvidenceRowMeta(&row, event.Evidence)
	case "navigation":
		row.Kind = "navigation"
		row.Data["evidenceId"], row.Data["name"], row.Data["state"] = event.Evidence.ID, event.Evidence.Name, event.Evidence.State
		applyEvidenceRowMeta(&row, event.Evidence)
	case "decision_result":
		row.Kind = "decision_result"
		row.Data["evidenceId"], row.Data["name"], row.Data["state"] = event.Evidence.ID, event.Evidence.Name, event.Evidence.State
		applyEvidenceRowMeta(&row, event.Evidence)
	case "decision":
		row.Kind = "decision"
		row.Data["decisionId"], row.Data["level"], row.Data["state"] = event.Evidence.ID, event.Evidence.Level, event.Evidence.State
		applyEvidenceRowMeta(&row, event.Evidence)
		row.ActionKind = event.ActionKind
		row.ActionPayload = event.ActionPayload
		row.Meta = event.Meta
	default:
		return row, errors.New("未知的会话事件类型")
	}
	return row, nil
}

func applyEvidenceRowMeta(row *sessionEventPageRow, ev store.SessionEvidence) {
	if ev.Summary != "" {
		row.Summary = ev.Summary
		row.Data["summary"] = ev.Summary
	}
	if ev.ToolName != "" {
		row.ToolName = ev.ToolName
		row.Data["toolName"] = ev.ToolName
	}
	if ev.Status != "" {
		row.Status = ev.Status
		row.Data["status"] = ev.Status
	}
	row.NavTarget = ev.NavTarget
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
