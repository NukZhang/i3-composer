package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	sessionKeyHeader       = "X-I3-Session-Key"
	sessionPrincipalHeader = "X-I3-Session-Principal"
	sessionRoleHeader      = "X-I3-Session-Role"
	maxSessionInput        = 16 << 10
	maxSessionReply        = 32 << 10
	maxSessionContext      = 128 << 10
	maxSessionTurns        = 128
)

var (
	sessionIDPattern   = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
	turnIDPattern      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	sessionPrincipal   = regexp.MustCompile(`^[a-zA-Z0-9:_-]{1,128}$`)
	errSessionEvidence = errors.New("会话转录缺失或无法核对")
	errSessionTurnID   = errors.New("同一轮次标识已用于其他输入")
)

type agentSessions struct {
	ingressDigest    []byte
	transcripts      *artifacts.Store
	draft            *agentexec.SessionDraft
	project          *agentSessionProject
	executor         ProjectSessionExecutor
	activeExecutions sync.Map // sessionID 到本进程正在执行的代次
}

// ConfigureAgentSessions 只在部署方已接入可信身份网关后调用。可切换的角色 Cookie
// 保留动作判定，还须与网关注入的主体、角色及凭据同时匹配。
func (s *Server) ConfigureAgentSessions(ingressDigest, root, revision, artifactsRoot string) error {
	verifier := agentInvokeVerifier(ingressDigest)
	if len(verifier) == 0 {
		return errors.New("会话接入凭据需要 SHA-256 摘要")
	}
	draft, err := agentexec.NewSessionDraft(s.WorkerModel, revision)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(root) {
		return errors.New("会话转录目录必须是单独配置的绝对路径")
	}
	if err := sessionRootIsPrivate(root, s.WebDir, artifactsRoot); err != nil {
		return err
	}
	blobs, err := artifacts.NewPrivate(root)
	if err != nil {
		return err
	}
	// 再按真实路径核对一次，防止上级目录的符号链接把正文放进公开目录。
	if err := sessionRootIsPrivate(root, s.WebDir, artifactsRoot); err != nil {
		return err
	}
	s.agentSessions = &agentSessions{ingressDigest: verifier, transcripts: blobs, draft: draft}
	return nil
}

func sessionRootIsPrivate(root string, publicRoots ...string) error {
	root = sessionFilesystemPath(root)
	for _, other := range publicRoots {
		if other == "" {
			continue
		}
		other = sessionFilesystemPath(other)
		if root == other ||
			strings.HasPrefix(root, other+string(filepath.Separator)) ||
			strings.HasPrefix(other, root+string(filepath.Separator)) {
			return errors.New("会话转录目录须与静态站点和通用制品目录分开")
		}
	}
	return nil
}

func sessionFilesystemPath(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func singleSessionHeader(r *http.Request, name string) string {
	values := r.Header.Values(name)
	if len(values) == 1 {
		return values[0]
	}
	return ""
}

func (s *Server) authorizeAgentSession(w http.ResponseWriter, r *http.Request, c reqCtx, write bool) (string, error) {
	w.Header().Set("Cache-Control", "private, no-store")
	if s.agentSessions == nil || c.requireSigned() != nil {
		return "", ErrForbidden
	}
	principal := singleSessionHeader(r, sessionPrincipalHeader)
	credential := singleSessionHeader(r, sessionKeyHeader)
	key := sha256.Sum256([]byte(credential))
	if len(credential) < 32 || subtle.ConstantTimeCompare(key[:], s.agentSessions.ingressDigest) != 1 ||
		singleSessionHeader(r, sessionRoleHeader) != c.Role.String() || !sessionPrincipal.MatchString(principal) {
		return "", ErrForbidden
	}
	if write {
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			return "", ErrForbidden
		}
		if value := r.Header.Get("Origin"); value != "" {
			origin, err := url.Parse(value)
			if err != nil || (origin.Scheme != "https" && origin.Scheme != "http") || !strings.EqualFold(origin.Host, r.Host) {
				return "", ErrForbidden
			}
		}
	}
	return artifacts.DigestOf([]byte(principal)), nil
}

func decodeAgentSessionBody(w http.ResponseWriter, r *http.Request, dst any) error {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		return errBadRequest
	}
	body := http.MaxBytesReader(w, r.Body, 6*maxSessionInput+512)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return errTooLarge
		}
		return errBadRequest
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return errBadRequest
	}
	return nil
}

func (s *Server) createAgentSession(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	var body *struct{}
	if err := decodeAgentSessionBody(w, r, &body); err != nil {
		return err
	}
	if body == nil {
		return errBadRequest
	}
	p := store.SessionCreated{
		ID: rand.Text(), AgentID: agentexec.SuperAgentID,
		DraftVersion: s.agentSessions.draft.Version(), OwnerDigest: principal,
	}
	f, err := s.Log.Append(r.Context(), store.SessionLedger(p.ID), store.FactSessionCreated, c.Role.String(), p,
		store.AppendCondition{AfterSeq: 0})
	if err != nil {
		return err
	}
	view, err := store.ProjectSession(p.ID, []store.Fact{f})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, view.Session)
	return nil
}

func (s *Server) readAgentSession(r *http.Request, id string) (store.SessionView, error) {
	if !sessionIDPattern.MatchString(id) {
		return store.SessionView{}, errNotFound
	}
	view, err := s.loadAgentSession(r.Context(), id)
	if err == nil && view.Session.ID == "" {
		err = errNotFound
	}
	return view, err
}

func (s *Server) loadAgentSession(ctx context.Context, id string) (store.SessionView, error) {
	facts, err := s.Log.Load(ctx, store.SessionLedger(id))
	if err != nil {
		return store.SessionView{}, err
	}
	return store.ProjectSession(id, facts)
}

func (s *Server) readableAgentSession(w http.ResponseWriter, r *http.Request, c reqCtx) (store.SessionView, error) {
	principal, err := s.authorizeAgentSession(w, r, c, false)
	if err != nil {
		return store.SessionView{}, err
	}
	view, err := s.readAgentSession(r, c.ItemID)
	if err != nil {
		return store.SessionView{}, err
	}
	// 入口主体归属是私有转录的访问依据。
	if view.OwnerDigest != principal {
		return store.SessionView{}, ErrForbidden
	}
	if view.Session.Binding != nil {
		return view, s.authorizeBoundSession(view, principal, c.Role, ActSessionRead)
	}
	return view, nil
}

func (s *Server) getAgentSession(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	view, err := s.readableAgentSession(w, r, c)
	if err != nil {
		return err
	}
	// 从项目打开时，摘要必须与链接里的项目一致，才能继续读取该会话的事件。
	if projects, scoped := r.URL.Query()["project"]; scoped &&
		(len(projects) != 1 || view.Session.Binding == nil || view.Session.Binding.ProjectID != projects[0]) {
		return ErrForbidden
	}
	writeJSON(w, http.StatusOK, view.Session)
	return nil
}

type agentSessionTurnResponse struct {
	store.SessionTurnRecord
	Transcript domain.SessionTranscript `json:"transcript"`
}

func (s *Server) sessionTranscript(ref store.SessionTranscriptRef) (domain.SessionTranscript, error) {
	if ref.Bytes > 6*(maxSessionInput+maxSessionReply)+128 {
		return domain.SessionTranscript{}, errSessionEvidence
	}
	b, err := s.agentSessions.transcripts.GetSized(ref.Digest, ref.Bytes)
	var turn domain.SessionTranscript
	if err != nil || int64(len(b)) != ref.Bytes || json.Unmarshal(b, &turn) != nil ||
		turn.Version != 1 || strings.TrimSpace(turn.Input) == "" || strings.TrimSpace(turn.Reply) == "" ||
		len(turn.Input) > maxSessionInput || len(turn.Reply) > maxSessionReply {
		return domain.SessionTranscript{}, errSessionEvidence
	}
	return turn, nil
}

func sessionEvidenceUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"code": "SESSION_TRANSCRIPT_UNAVAILABLE", "unknown": true, "error": "判不了，会话转录缺失或摘要不符",
	})
}

func (s *Server) getAgentSessionTurns(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	view, err := s.readableAgentSession(w, r, c)
	if err != nil {
		return err
	}
	if view.Session.Binding != nil {
		return ErrForbidden
	}
	turns := make([]agentSessionTurnResponse, 0, len(view.Turns))
	for _, record := range view.Turns {
		turn, err := s.sessionTranscript(record.Ref)
		if err != nil {
			sessionEvidenceUnavailable(w)
			return nil
		}
		turns = append(turns, agentSessionTurnResponse{SessionTurnRecord: record, Transcript: turn})
	}
	writeJSON(w, http.StatusOK, map[string]any{"turns": turns})
	return nil
}

func findAgentSessionTurn(view store.SessionView, id string) *store.SessionTurnRecord {
	for i := range view.Turns {
		if view.Turns[i].ID == id {
			return &view.Turns[i]
		}
	}
	return nil
}

func (s *Server) respondAgentSessionTurn(w http.ResponseWriter, record store.SessionTurnRecord, input string) error {
	turn, err := s.sessionTranscript(record.Ref)
	if err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	if turn.Input != input {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "SESSION_TURN_ID_CONFLICT", "error": errSessionTurnID.Error()})
		return nil
	}
	writeJSON(w, http.StatusOK, agentSessionTurnResponse{SessionTurnRecord: record, Transcript: turn})
	return nil
}

func (s *Server) appendAgentSessionTurn(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	view, err := s.readAgentSession(r, c.ItemID)
	if err != nil {
		return err
	}
	if view.OwnerDigest != principal || view.Session.AgentID != agentexec.SuperAgentID {
		return ErrForbidden
	}
	if view.Session.Binding != nil {
		if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
			return err
		}
		writeJSON(w, http.StatusConflict, map[string]string{"code": "SESSION_USE_MESSAGES", "error": "项目会话使用消息入口"})
		return nil
	}
	var input struct {
		ID   string `json:"turnId"`
		Text string `json:"input"`
	}
	if err := decodeAgentSessionBody(w, r, &input); err != nil {
		return err
	}
	if !turnIDPattern.MatchString(input.ID) || strings.TrimSpace(input.Text) == "" {
		return errBadRequest
	}
	if len(input.Text) > maxSessionInput {
		return errTooLarge
	}
	if record := findAgentSessionTurn(view, input.ID); record != nil {
		return s.respondAgentSessionTurn(w, *record, input.Text)
	}
	if view.Session.DraftVersion != s.agentSessions.draft.Version() {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "SESSION_DRAFT_CHANGED", "error": "会话绑定的草稿版本不可用"})
		return nil
	}

	history, historyBytes, err := s.agentSessionHistory(view, input.Text)
	if err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	if len(history) >= maxSessionTurns || historyBytes >= maxSessionContext {
		return errTooLarge
	}
	// 规则区与「用了哪几版」的事实一起构造：注入什么、记账什么必须是同一份集合，
	// 否则事后按印记回答「当时用的是哪版规则」会与模型实际看到的不一致。
	// 旧账本里没有绑定的会话（试点之前创建）不属于任何项目，因此没有规则区。
	projectID := ""
	if view.Session.Binding != nil {
		projectID = view.Session.Binding.ProjectID
	}
	applied, err := s.projectRulePrompt(r.Context(), projectID)
	if err != nil {
		return err
	}
	reply, err := s.agentSessions.draft.Run(r.Context(), history, input.Text, applied.Block)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"code": "SESSION_DRAFT_FAILED", "error": "会话草稿执行失败"})
		return nil
	}
	if err := r.Context().Err(); err != nil {
		return err
	}
	if len(reply) > maxSessionReply || historyBytes+len(reply) > maxSessionContext {
		return errTooLarge
	}
	ref, err := s.putAgentSessionTranscript(input.Text, reply)
	if err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	p := store.SessionTurn{ID: input.ID, Kind: "text", Status: "completed", Ref: ref}
	// 定序只由读到的 head 决定。输家不得用旧历史重新执行或把草稿当成已提交回复。
	f, err := s.Log.AppendOp(r.Context(), store.SessionLedger(c.ItemID), "turn/"+input.ID, store.FactSessionAppended,
		c.Role.String(), p, store.AppendCondition{AfterSeq: view.Seq})
	if err != nil {
		return err
	}
	// AppendOp 可返回并发赢家的事实。按赢家引用回读并核对输入，不返回本进程的候选回复。
	var committed store.SessionTurn
	if err := json.Unmarshal(f.Payload, &committed); err != nil {
		return err
	}
	// 规则印记与回复同一轮落账。写在回复之后：回复没提交，就没有「这一轮用了哪版规则」
	// 可记；写失败也不回滚回复（账本只追加），印记缺失只让事后核对该轮时判不了。
	s.recordRuleApplied(r.Context(), c.Role.String(), "superagent-turn/"+input.ID, projectID, applied)
	return s.respondAgentSessionTurn(w, store.SessionTurnRecord{SessionTurn: committed, Seq: f.Seq, At: f.At}, input.Text)
}
