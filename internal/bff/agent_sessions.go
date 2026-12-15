package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	sessionKeyHeader            = "X-I3-Session-Key"
	sessionPrincipalHeader      = "X-I3-Session-Principal"
	sessionRoleHeader           = "X-I3-Session-Role"
	nativeSessionPrincipal      = "workbench"
	defaultDraftRevision        = "super-agent-v1"
	missingNativeTranscriptText = "[该轮历史转录文件不可用]"
	maxSessionInput             = 16 << 10
	maxSessionReply             = 32 << 10
	maxSessionContext           = 128 << 10
	maxSessionTurns             = 128
	maxSessionListLimit         = 200
)

var (
	sessionIDPattern   = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
	turnIDPattern      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	sessionPrincipal   = regexp.MustCompile(`^[a-zA-Z0-9:_-]{1,128}$`)
	errSessionEvidence = errors.New("会话转录缺失或无法核对")
	errSessionTurnID   = errors.New("同一轮次标识已用于其他输入")
)

type activeSessionRun struct {
	turnID    string
	cancel    context.CancelFunc
	cancelled atomic.Bool
}

type agentSessions struct {
	native bool
	// demo 表示已接入可信网关但未配置试点授权文件时启用的演示模式（#IL26T1）。
	// 它和 native 一样放开四角色，但走网关身份、签名 Cookie 与私有转录归属的校验，
	// 且不向公开 SSE 推送会话元数据。显式字段而不是在各 handler 里判断「project 为空」，
	// 是为了让「试点名单缺失」与「部署方选择了演示」不会混成同一种状态。
	demo             bool
	ingressDigest    []byte
	transcripts      *artifacts.Store
	draft            *agentexec.SessionDraft
	project          *agentSessionProject
	executor         ProjectSessionExecutor
	activeExecutions sync.Map // sessionID 到本进程正在执行的代次

	runMu          sync.Mutex
	inFlight       map[string]bool
	runningCancels map[string]*activeSessionRun
	wakeCh         chan struct{}
}

func (a *agentSessions) isNativeMode() bool {
	return a != nil && a.native
}

func (a *agentSessions) initRuntime() {
	a.inFlight = map[string]bool{}
	a.runningCancels = map[string]*activeSessionRun{}
	a.wakeCh = make(chan struct{}, 1)
}

// enabled 表示本部署已经启用任一会话模式。调度器、到期处置与待办聚合都按它判断
// 「有没有会话账本要读」，避免漏掉演示模式而把已登记的会话当成不存在。
func (a *agentSessions) enabled() bool {
	return a != nil && (a.native || a.demo || a.project != nil)
}

// AgentSessionsGatewayEnabled 报告「网关模式的会话已装配、但还没有决定是否演示」。
// 启动流程据此区分三种部署：原生模式、已配授权文件的试点、缺授权文件的网关模式。
// 一旦进入演示或试点，它返回 false——两种状态都已由别的判据表达。
func (s *Server) AgentSessionsGatewayEnabled() bool {
	return s.agentSessions != nil && !s.agentSessions.native && !s.agentSessions.demo && s.agentSessions.project == nil
}

// AgentSessionDemoEnabled 供启动流程与测试核对演示模式是否生效。
func (s *Server) AgentSessionDemoEnabled() bool {
	return s.agentSessions != nil && s.agentSessions.demo
}

// openToWorkbench 表示四角色共用操作权限、并按会话自己的绑定项目校验。
// native 由 #IL26FD 引入；demo 是未配置试点授权文件时的演示形态（#IL26T1）。
func (a *agentSessions) openToWorkbench() bool {
	return a != nil && (a.native || a.demo)
}

// enforcesDraftVersion 表示继续对话前要求会话绑定的草稿/执行器版本仍有效。
// 原型试点与演示模式都校验：换模型或换提示词后旧会话不能静默换人作答。
// 只有原生工作台模式按设计放开——它的版本随部署滚动，历史会话仍可续聊（#IL26FD）。
func (a *agentSessions) enforcesDraftVersion() bool {
	return a != nil && !a.native
}

// authorizeProject 是「主体能否以该角色执行会话动作」的唯一入口。
// native/demo 信任签名会话与网关一致性校验，因此四种角色都可操作；
// pilot 还须授权文件里的项目名单（authors/auditors）。
func (a *agentSessions) authorizeProject(principal string, role Role, act Act) bool {
	if a == nil || !role.Valid() {
		return false
	}
	if a.openToWorkbench() {
		return true
	}
	return a.project != nil && a.project.allows(principal, role, act)
}

// permitsProject 判定绑定的项目是否在本部署的会话范围内。项目存在与归档由
// sessionProjectStatus 判定；pilot 额外要求会话属于授权文件里的唯一项目。
func (a *agentSessions) permitsProject(id string) bool {
	if a == nil || id == "" {
		return false
	}
	if a.openToWorkbench() {
		return true
	}
	return a.project != nil && a.project.id == id
}

func (a *agentSessions) wake() {
	if a == nil || a.wakeCh == nil {
		return
	}
	select {
	case a.wakeCh <- struct{}{}:
	default:
	}
}

func (a *agentSessions) tryMarkInFlight(id string) bool {
	a.runMu.Lock()
	defer a.runMu.Unlock()
	if a.inFlight[id] {
		return false
	}
	a.inFlight[id] = true
	return true
}

func (a *agentSessions) unmarkInFlight(id string) {
	a.runMu.Lock()
	delete(a.inFlight, id)
	a.runMu.Unlock()
}

func (a *agentSessions) isInFlight(id string) bool {
	a.runMu.Lock()
	defer a.runMu.Unlock()
	return a.inFlight[id]
}

func (a *agentSessions) registerRun(id, turnID string, cancel context.CancelFunc) *activeSessionRun {
	run := &activeSessionRun{turnID: turnID, cancel: cancel}
	a.runMu.Lock()
	a.runningCancels[id] = run
	a.runMu.Unlock()
	return run
}

func (a *agentSessions) unregisterRun(id string, run *activeSessionRun) {
	a.runMu.Lock()
	if a.runningCancels[id] == run {
		delete(a.runningCancels, id)
	}
	a.runMu.Unlock()
}

func (a *agentSessions) cancelRun(id string) bool {
	a.runMu.Lock()
	run := a.runningCancels[id]
	a.runMu.Unlock()
	if run == nil {
		return false
	}
	run.cancelled.Store(true)
	run.cancel()
	return true
}

func (a *agentSessions) isRunning(id string) bool {
	a.runMu.Lock()
	defer a.runMu.Unlock()
	return a.inFlight[id] || a.runningCancels[id] != nil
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
	as := &agentSessions{ingressDigest: verifier, transcripts: blobs, draft: draft}
	as.initRuntime()
	s.agentSessions = as
	return nil
}

// enableAgentSessionDemo 把已接入网关但没有试点授权文件的部署切到演示模式（#IL26T1）。
// 试点名单只有部署方才知道；未配置时按设计只能拒绝一切项目会话，而演示要求四个工作台
// 角色都能从已登记项目打开对话。这里改由「项目已登记且未归档」替代名单，签名会话、
// 网关凭据/主体/角色一致、写入同源与私有转录归属仍逐项校验（宪法第 V 条）。
func (s *Server) EnableAgentSessionDemo() error {
	if s.agentSessions == nil {
		return errors.New("演示模式依赖已启用的可信会话网关")
	}
	if s.agentSessions.native || s.agentSessions.project != nil {
		return errors.New("演示模式只在未配置试点授权文件时启用")
	}
	s.agentSessions.demo = true
	return nil
}

// ConfigureNativeAgentSessions 启用原生工作台 Super Agent 会话模式（#IL26FD）：
// 不依赖外部可信网关请求头与单项目白名单文件，复用工作台既有签名 Cookie，
// 开放多项目与 BA/PA/DA/SA 四角色对话、会话列表、取消执行及 SSE 实时通知。
func (s *Server) ConfigureNativeAgentSessions(root, revision, artifactsRoot string) error {
	if strings.TrimSpace(revision) == "" {
		revision = defaultDraftRevision
	}
	draft, err := agentexec.NewSessionDraft(s.WorkerModel, revision)
	if err != nil {
		return err
	}
	if strings.TrimSpace(root) == "" {
		return errors.New("会话转录目录不能为空")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if err := nativeSessionRootIsPrivate(absRoot, s.WebDir, artifactsRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(absRoot, 0o700); err != nil {
		return err
	}
	blobs, err := artifacts.NewPrivate(absRoot)
	if err != nil {
		return err
	}
	if err := nativeSessionRootIsPrivate(absRoot, s.WebDir, artifactsRoot); err != nil {
		return err
	}
	as := &agentSessions{native: true, transcripts: blobs, draft: draft}
	as.initRuntime()
	as.executor = newSuperAgentExecutor(s)
	s.agentSessions = as
	return nil
}

// notifyNativeSession 仅在原生工作台模式下向既有 SSE 通道广播会话状态变更（仅传元数据、不传正文），
// 确保外部可信网关模式下公开 SSE 零泄露既有行为完全不变。
func (s *Server) notifyNativeSession(sessionID, projectID, typ string, extra map[string]any) {
	// 演示模式沿用试点部署的公开 SSE 边界：会话私有账本不进入公开时间线（宪法 I 的
	// 「私有资源归属继续校验」），页面仍按原有轮询与事实通知刷新。
	if s.agentSessions == nil || !s.agentSessions.native {
		return
	}
	payload := map[string]any{"sessionId": sessionID}
	if projectID != "" {
		payload["projectId"] = projectID
	}
	for k, v := range extra {
		payload[k] = v
	}
	s.publish("sessions", typ, payload)
}

// RecordSessionEvidence 为服务端可信生产者（含 P0-2 工具执行器）落链工具/制品证据并在原生模式触发 SSE。
func (s *Server) RecordSessionEvidence(ctx context.Context, sessionID, actor string, evidence store.SessionEvidence) (store.Fact, error) {
	if actor == "" {
		actor = agentexec.SuperAgentID
	}
	for ctx.Err() == nil {
		view, err := s.loadAgentSession(ctx, sessionID)
		if err != nil {
			return store.Fact{}, err
		}
		if view.Session.ID == "" {
			return store.Fact{}, errNotFound
		}
		f, err := s.Log.Append(ctx, store.SessionLedger(sessionID), store.FactSessionEvidenceRecorded, actor, evidence,
			store.AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			projectID := ""
			if view.Session.Binding != nil {
				projectID = view.Session.Binding.ProjectID
			}
			s.notifyNativeSession(sessionID, projectID, store.FactSessionEvidenceRecorded, map[string]any{
				"kind": evidence.Kind, "evidenceId": evidence.ID, "state": evidence.State,
			})
			return f, nil
		}
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return store.Fact{}, err
		}
	}
	return store.Fact{}, ctx.Err()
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

// nativeSessionRootIsPrivate 为原生模式校验转录目录边界（#IL27G6）：
// 允许落到 ARTIFACT_DIR 下的独立隔离目录（如 .session-transcripts）以复用持久化卷，
// 但严禁与静态站点 WebDir、制品根目录本身或 blobs/isolated/prototype-snapshots 命名空间重叠。
func nativeSessionRootIsPrivate(root, webDir, artifactsRoot string) error {
	if err := sessionRootIsPrivate(root, webDir); err != nil {
		return err
	}
	if strings.TrimSpace(artifactsRoot) == "" {
		return nil
	}
	r := sessionFilesystemPath(root)
	a := sessionFilesystemPath(artifactsRoot)
	if r == a || strings.HasPrefix(a, r+string(filepath.Separator)) {
		return errors.New("原生会话转录目录须独立于通用制品根目录")
	}
	return sessionRootIsPrivate(r,
		filepath.Join(a, "blobs"),
		filepath.Join(a, "isolated"),
		filepath.Join(a, "prototype-snapshots"),
	)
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
	var principal string
	if s.agentSessions.native {
		if !c.Role.Valid() {
			return "", ErrForbidden
		}
		principal = nativeSessionPrincipal
	} else {
		principal = singleSessionHeader(r, sessionPrincipalHeader)
		credential := singleSessionHeader(r, sessionKeyHeader)
		key := sha256.Sum256([]byte(credential))
		if len(credential) < 32 || subtle.ConstantTimeCompare(key[:], s.agentSessions.ingressDigest) != 1 ||
			singleSessionHeader(r, sessionRoleHeader) != c.Role.String() || !sessionPrincipal.MatchString(principal) {
			return "", ErrForbidden
		}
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

func sanitizePageContext(in *domain.SessionPageContext) (*domain.SessionPageContext, error) {
	if in == nil {
		return nil, nil
	}
	out := &domain.SessionPageContext{
		View:      strings.TrimSpace(in.View),
		ProjectID: strings.TrimSpace(in.ProjectID),
		UnitID:    strings.TrimSpace(in.UnitID),
		ItemID:    strings.TrimSpace(in.ItemID),
		Artifact:  strings.TrimSpace(in.Artifact),
		URL:       strings.TrimSpace(in.URL),
	}
	if len(out.View) > 256 || len(out.ProjectID) > 256 || len(out.UnitID) > 256 ||
		len(out.ItemID) > 256 || len(out.Artifact) > 256 || len(out.URL) > 1024 {
		return nil, errBadRequest
	}
	if out.View == "" && out.ProjectID == "" && out.UnitID == "" &&
		out.ItemID == "" && out.Artifact == "" && out.URL == "" {
		return nil, nil
	}
	return out, nil
}

func decodeAgentSessionBody(w http.ResponseWriter, r *http.Request, dst any) error {
	// 请求体上限是正文上限 + 附件合计上限 + 表单杂项（Gitee #IL2D3O）：
	// 只按 maxSessionInput 卡会先把合法附件判成 413，用户看不出是哪份超了。
	// 附件本身的单条/合计/数量上限在 validateSessionAttachments 里逐条判。
	return decodeAgentSessionBodyLimit(w, r, 6*maxSessionInput+sessionAttachmentsTotalLimit+512, dst)
}

func decodeAgentSessionBodyLimit(w http.ResponseWriter, r *http.Request, limit int64, dst any) error {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		return errBadRequest
	}
	body := http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var limitErr *http.MaxBytesError
		if errors.As(err, &limitErr) {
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
	if !s.agentSessions.native {
		// 演示模式沿用试点入口：单轮草稿与 /turns 只在原生模式提供，
		// 演示只开放项目 Goal 会话与消息队列，避免出现两套并存的会话语义。
		// agentId（Gitee #IL2RJ3）在演示模式同样可指定：会话归属校验一项不减。
		var body *struct {
			AgentID string `json:"agentId,omitempty"`
		}
		if err := decodeAgentSessionBody(w, r, &body); err != nil {
			return err
		}
		if body == nil {
			return errBadRequest
		}
		agentID, err := s.sessionCreationAgent(r.Context(), strings.TrimSpace(body.AgentID))
		if err != nil {
			return err
		}
		p := store.SessionCreated{
			ID: rand.Text(), AgentID: agentID,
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

	var body *struct {
		ProjectID string `json:"projectId,omitempty"`
		Title     string `json:"title,omitempty"`
		RequestID string `json:"requestId,omitempty"`
		// AgentID 是「正在跟谁说话」（Gitee #IL2RJ3）。空或 superagent 保持既有语义；
		// 指定具体 Agent 只允许无项目绑定的会话，项目协调仍是 SuperAgent 独占。
		AgentID string `json:"agentId,omitempty"`
	}
	if err := decodeAgentSessionBody(w, r, &body); err != nil {
		return err
	}
	if body == nil {
		return errBadRequest
	}
	projectID := strings.TrimSpace(body.ProjectID)
	title := strings.TrimSpace(body.Title)
	requestID := strings.TrimSpace(body.RequestID)
	if len([]rune(title)) > 120 {
		return errBadRequest
	}
	if requestID != "" && !turnIDPattern.MatchString(requestID) {
		return errBadRequest
	}
	ctx := r.Context()
	requestedAgent := strings.TrimSpace(body.AgentID)
	if projectID != "" {
		// 项目协调会话的 Goal / Dispatch 身份只属于 SuperAgent；带别的 agentId 建项目会话
		// 会让「和谁说」与「谁在协调」对不上，因此显式拒绝，而不是悄悄按 SuperAgent 落账。
		if requestedAgent != "" && requestedAgent != agentexec.SuperAgentID {
			writeSessionProblem(w, http.StatusBadRequest, "SESSION_AGENT_PROJECT_CONFLICT",
				"项目协调会话只能由 SuperAgent 主持；具体 Agent 请开不带项目的会话")
			return nil
		}
		return s.createBoundProjectSession(w, r, c, principal, projectID, requestID, title)
	}
	// 具体 Agent 必须是可对话的已登记主体；读不到定义或已停用直接拒绝，且不写任何事实。
	agentID, err := s.sessionCreationAgent(ctx, requestedAgent)
	if err != nil {
		return err
	}
	id := rand.Text()
	if requestID != "" {
		// 幂等键带上 AgentID：同一个人对同一个 Agent 重试复用同一会话，换了对象则另开一条。
		key, err := json.Marshal([]string{"session-native/v1", principal, requestID, agentID})
		if err != nil {
			return err
		}
		digest := sha256.Sum256(key)
		id = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])
		facts, err := s.Log.Load(ctx, store.SessionLedger(id))
		if err != nil {
			return err
		}
		if len(facts) != 0 {
			view, err := store.ProjectSession(id, facts)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, view.Session)
			return nil
		}
	}
	if err := s.indexAgentSession(ctx, id); err != nil {
		return err
	}
	p := store.SessionCreated{
		ID: id, AgentID: agentID,
		DraftVersion: s.agentSessions.projectVersion(), OwnerDigest: principal, Title: title,
	}
	f, err := s.Log.AppendOp(ctx, store.SessionLedger(p.ID), "session/create", store.FactSessionCreated, c.Role.String(), p,
		store.AppendCondition{AfterSeq: 0})
	if err != nil {
		return err
	}
	view, err := store.ProjectSession(p.ID, []store.Fact{f})
	if err != nil {
		return err
	}
	s.notifyNativeSession(p.ID, "", store.FactSessionCreated, map[string]any{"actor": c.Role.String()})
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
	if !s.agentSessions.native {
		// 入口主体归属是私有转录的访问依据。
		if view.OwnerDigest != principal {
			return store.SessionView{}, ErrForbidden
		}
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
	if !s.agentSessions.native && view.Session.Binding != nil {
		return ErrForbidden
	}
	turns := make([]agentSessionTurnResponse, 0, len(view.Turns))
	for _, record := range view.Turns {
		turn, err := s.sessionTranscript(record.Ref)
		if err != nil {
			// 原生模式下历史转录文件缺失（如旧容器临时目录遗留）优雅降级为占位正文，
			// 不阻断整条会话阅读；外部受信网关模式保持严格 503 核验语义（#IL27G6）。
			if s.agentSessions.isNativeMode() && errors.Is(err, errSessionEvidence) {
				turn = domain.SessionTranscript{
					Version:  1,
					Input:    missingNativeTranscriptText,
					Reply:    missingNativeTranscriptText,
					Model:    record.Model,
					Revision: record.Revision,
				}
			} else {
				sessionEvidenceUnavailable(w)
				return nil
			}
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
	if (!s.agentSessions.native && view.OwnerDigest != principal) || !s.sessionAllowsAgentTurn(r.Context(), view) {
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
		ID          string                     `json:"turnId"`
		Text        string                     `json:"input"`
		PageContext *domain.SessionPageContext `json:"pageContext,omitempty"`
		// Model 是本轮可选的模型覆盖（Gitee #IL2D3K）；空值沿用部署默认模型。
		Model string `json:"model,omitempty"`
	}
	if err := decodeAgentSessionBody(w, r, &input); err != nil {
		return err
	}
	// 白名单校验先于任何执行与落账：被拒的请求不改会话账本。
	model, err := s.sessionRequestModel(input.Model)
	if err != nil {
		return err
	}
	pageCtx, err := sanitizePageContext(input.PageContext)
	if err != nil {
		return err
	}
	if !s.agentSessions.native && pageCtx != nil {
		return errBadRequest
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
	if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.draft.Version() {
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
	runCtx, cancel := context.WithCancel(r.Context())
	activeRun := s.agentSessions.registerRun(c.ItemID, input.ID, cancel)
	defer func() {
		s.agentSessions.unregisterRun(c.ItemID, activeRun)
		cancel()
	}()
	s.notifyNativeSession(c.ItemID, projectID, store.FactSessionTurnStarted, map[string]any{"turnId": input.ID})
	// 具体 Agent 的会话（Gitee #IL2RJ3）只按它自己的定义作答：SuperAgent 的执行器挂着业务工具
	// 与 dispatch 身份，换一位去用会把准入与拍板绕过去（见 agent_session_agent.go 的取舍）。
	var reply, runModel string
	if view.Session.AgentID != agentexec.SuperAgentID {
		reply, runModel, err = s.runAgentSessionTurn(runCtx, view, store.SessionMessageRecord{
			SessionMessage: store.SessionMessage{Model: model, PageContext: pageCtx},
			State:          "running",
			Actor:          c.Role.String(),
		}, history, input.Text, nil, applied.Block)
	} else if s.agentSessions.executor != nil {
		// 挂装了原生会话执行器（P0-2 的 Super Agent Tool Calling）时，没绑定的自由会话也走执行器：
		// 「空对话 → 建项目」要求模型能调用 create_project 等工具（Gitee #IL31O0），
		// 只走草稿的话空对话里没有任何可用的业务工具。演示模式下 executor 为 nil，仍走草稿单轮，
		// 既有语义不变。
		reply, err = s.runProjectSessionExecutor(runCtx, view, store.SessionMessageRecord{
			SessionMessage: store.SessionMessage{ID: input.ID, Mode: "queue", Ref: store.SessionTranscriptRef{
				Digest: artifacts.DigestOf([]byte(input.Text)), Bytes: int64(len(input.Text)),
			}, PageContext: pageCtx, Model: model},
			Actor: c.Role.String(), State: "running",
		}, "", history, input.Text, nil, applied.Block)
		if activeRun.cancelled.Load() {
			s.notifyNativeSession(c.ItemID, projectID, "session.turn.cancelled", map[string]any{"turnId": input.ID})
			writeSessionProblem(w, http.StatusConflict, "SESSION_TURN_CANCELLED", "会话轮次已取消")
			return nil
		}
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"code": "SESSION_DRAFT_FAILED", "error": "会话草稿执行失败"})
			return nil
		}
		if ctxErr := r.Context().Err(); ctxErr != nil {
			return ctxErr
		}
		if len(reply) > maxSessionReply || historyBytes+len(reply) > maxSessionContext {
			return errTooLarge
		}
		var modelName, rev string
		if s.agentSessions.native {
			modelName, rev = s.agentSessions.draft.ModelName(), s.agentSessions.draft.Revision()
			if model != "" {
				modelName = model
			}
		}
		ref, err := s.putAgentSessionTranscriptMeta(input.Text, reply, modelName, rev, pageCtx)
		if err != nil {
			sessionEvidenceUnavailable(w)
			return nil
		}
		p := store.SessionTurn{ID: input.ID, Kind: "text", Status: "completed", Ref: ref, Model: modelName,
			Revision: rev, RequestedModel: model}
		// 工具层会在同一轮里往会话账本补证据与补绑事实（#IL31O0），用入队时读到的序号提交
		// 单轮转录必然撞 CAS。这里按「同一条 turnID 只提交一次」的既有语义重读后重试。
		f, err := s.commitAgentSessionTurn(r.Context(), c.ItemID, c.Role.String(), p)
		if err != nil {
			return err
		}
		var committed store.SessionTurn
		if err := json.Unmarshal(f.Payload, &committed); err != nil {
			return err
		}
		s.recordRuleApplied(r.Context(), c.Role.String(), "superagent-turn/"+input.ID, projectID, applied)
		s.notifyNativeSession(c.ItemID, projectID, "session.turn.completed", map[string]any{"turnId": input.ID})
		return s.respondAgentSessionTurn(w, store.SessionTurnRecord{SessionTurn: committed, Seq: f.Seq, At: f.At}, input.Text)
	} else {
		reply, err = s.agentSessions.draft.RunTurn(runCtx, domain.TurnRequest{
			SessionID: c.ItemID, ProjectID: projectID, Role: c.Role.String(),
			TurnID: input.ID, History: history, Input: input.Text, PageContext: pageCtx, Rules: applied.Block,
			Model: model,
		})
	}
	if activeRun.cancelled.Load() {
		s.notifyNativeSession(c.ItemID, projectID, "session.turn.cancelled", map[string]any{"turnId": input.ID})
		writeSessionProblem(w, http.StatusConflict, "SESSION_TURN_CANCELLED", "会话轮次已取消")
		return nil
	}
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
	var modelName, rev string
	if s.agentSessions.native {
		modelName, rev = s.agentSessions.draft.ModelName(), s.agentSessions.draft.Revision()
		// 转录与账本写当轮实际使用的模型（Gitee #IL2D3K）：覆盖值优先，空值即默认。
		// 具体 Agent 的会话记上游回报的实际模型，与 SuperAgent 的取值口径一致。
		if model != "" {
			modelName = model
		}
		if runModel != "" {
			modelName = runModel
		}
	}
	ref, err := s.putAgentSessionTranscriptMeta(input.Text, reply, modelName, rev, pageCtx)
	if err != nil {
		sessionEvidenceUnavailable(w)
		return nil
	}
	p := store.SessionTurn{ID: input.ID, Kind: "text", Status: "completed", Ref: ref, Model: modelName,
		Revision: rev, RequestedModel: model}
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
	// 具体 Agent 的印记按它自己的 ID 落账（与平台员工派发同一口径）：回查「这一版 Agent 当时
	// 用的是哪版规则」要按 Agent 认得出，混进 superagent 就分不清是谁答的。
	s.recordRuleApplied(r.Context(), sessionAgentTurnActor(view), sessionAgentTurnKey(view, input.ID), projectID, applied)
	s.notifyNativeSession(c.ItemID, projectID, "session.turn.completed", map[string]any{"turnId": input.ID})
	return s.respondAgentSessionTurn(w, store.SessionTurnRecord{SessionTurn: committed, Seq: f.Seq, At: f.At}, input.Text)
}

type sessionListItem struct {
	ID               string `json:"id"`
	ProjectID        string `json:"projectId,omitempty"`
	Title            string `json:"title"`
	GoalID           string `json:"goalId,omitempty"`
	DispatchID       string `json:"dispatchId,omitempty"`
	Status           string `json:"status"`
	CreatedBy        string `json:"createdBy"`
	Role             string `json:"role"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
	LastMessage      string `json:"lastMessage,omitempty"`
	MessageCount     int    `json:"messageCount"`
	TurnCount        int    `json:"turnCount"`
	PendingDecisions int    `json:"pendingDecisions"`
	Running          bool   `json:"running"`
	DraftVersion     string `json:"draftVersion,omitempty"`
	// AgentID/AgentName 回显「这条会话在跟谁说话」（Gitee #IL2RJ3）：页头与历史列表据此
	// 显示归属，不再一律写成 SuperAgent。
	AgentID          string `json:"agentId,omitempty"`
	AgentName        string `json:"agentName,omitempty"`
	ConversationHref string `json:"conversationHref"`
}

func (s *Server) listAgentSessions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, false)
	if err != nil {
		return err
	}
	query := r.URL.Query()
	projectFilter := strings.TrimSpace(query.Get("project"))
	limit := 50
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxSessionListLimit {
			return errBadRequest
		}
		limit = parsed
	}
	ctx := r.Context()
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil {
		return err
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return err
	}
	showText := s.agentSessions.openToWorkbench() || c.Role == RoleBA || c.Role == RolePA
	items := make([]sessionListItem, 0, len(ids))
	for _, id := range ids {
		view, err := s.loadAgentSession(ctx, id)
		if err != nil || view.Session.ID == "" {
			continue
		}
		// 原生模式按项目全角色共享列表；演示与试点仍只列本人拥有的会话，
		// 私有转录归属不因放开角色名单而消失。
		if !s.agentSessions.native {
			if view.OwnerDigest != principal {
				continue
			}
			if view.Session.Binding != nil && s.authorizeBoundSession(view, principal, c.Role, ActSessionRead) != nil {
				continue
			}
		}
		projectID, goalID, dispatchID := "", "", ""
		if view.Session.Binding != nil {
			projectID = view.Session.Binding.ProjectID
			goalID = view.Session.Binding.GoalID
			dispatchID = view.Session.Binding.DispatchID
		}
		if projectFilter != "" && projectID != projectFilter {
			continue
		}
		items = append(items, s.buildSessionListItem(ctx, view, projectID, goalID, dispatchID, showText))
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].UpdatedAt != items[j].UpdatedAt {
			return items[i].UpdatedAt > items[j].UpdatedAt
		}
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].ID < items[j].ID
	})
	if len(items) > limit {
		items = items[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": items})
	return nil
}

func (s *Server) buildSessionListItem(ctx context.Context, view store.SessionView, projectID, goalID, dispatchID string, showText bool) sessionListItem {
	running := view.Active != "" || s.agentSessions.isRunning(view.Session.ID)
	status := "idle"
	if running {
		status = "running"
	} else if len(view.Messages) > 0 {
		last := view.Messages[len(view.Messages)-1]
		if last.State == "failed" {
			if last.Code == "SESSION_TURN_CANCELLED" {
				status = "cancelled"
			} else {
				status = "failed"
			}
		}
	}
	pendingDecisions := 0
	for _, d := range view.Decisions {
		if d.Blocking() {
			pendingDecisions++
		}
	}
	msgCount := 0
	for _, ev := range view.Events {
		if ev.Kind == "text" {
			msgCount++
		}
	}
	if msgCount == 0 && len(view.Turns) > 0 {
		msgCount = 2 * len(view.Turns)
	}
	title := strings.TrimSpace(view.Session.Title)
	lastMessage := ""
	if showText {
		if title == "" {
			if len(view.Messages) > 0 {
				if text, err := s.sessionMessageText(view.Messages[0].Ref); err == nil {
					title = compactSessionSummary(text, 48)
				}
			} else if len(view.Turns) > 0 {
				if turn, err := s.sessionTranscript(view.Turns[0].Ref); err == nil {
					title = compactSessionSummary(turn.Input, 48)
				}
			}
		}
		for i := len(view.Events) - 1; i >= 0; i-- {
			ev := view.Events[i]
			if ev.Kind != "text" {
				continue
			}
			if ev.Speaker == "superagent" {
				if turn, err := s.sessionTranscript(ev.Ref); err == nil {
					lastMessage = compactSessionSummary(turn.Reply, 120)
					break
				}
			} else if ev.Speaker == "human" {
				if text, err := s.sessionMessageText(ev.Ref); err == nil {
					lastMessage = compactSessionSummary(text, 120)
					break
				}
			}
		}
		if lastMessage == "" && len(view.Turns) > 0 {
			if turn, err := s.sessionTranscript(view.Turns[len(view.Turns)-1].Ref); err == nil {
				lastMessage = compactSessionSummary(turn.Reply, 120)
			}
		}
	}
	if title == "" {
		if goalID != "" {
			title = goalID
		} else {
			title = "新对话"
		}
	}
	role := view.LastActor
	if role == "" {
		role = view.CreatedBy
	}
	href := "/conversation?" + url.Values{"session": {view.Session.ID}, "view": {"chat"}}.Encode()
	if projectID != "" {
		href = conversationHref(projectID, view.Session.ID)
	}
	// 具体 Agent 的会话在页头显示归属；读不到定义时只回 ID，不编名字。
	agentName := ""
	if view.Session.AgentID != "" && view.Session.AgentID != agentexec.SuperAgentID {
		if a, err := s.sessionAgentOf(ctx, view.Session.AgentID); err == nil {
			agentName = sessionAgentName(a)
		}
	}
	return sessionListItem{
		ID:               view.Session.ID,
		ProjectID:        projectID,
		Title:            title,
		GoalID:           goalID,
		DispatchID:       dispatchID,
		Status:           status,
		CreatedBy:        view.CreatedBy,
		Role:             role,
		CreatedAt:        view.Session.CreatedAt,
		UpdatedAt:        view.Session.LastActiveAt,
		LastMessage:      lastMessage,
		MessageCount:     msgCount,
		TurnCount:        view.Session.TurnCount,
		PendingDecisions: pendingDecisions,
		Running:          running,
		DraftVersion:     view.Session.DraftVersion,
		AgentID:          view.Session.AgentID,
		AgentName:        agentName,
		ConversationHref: href,
	}
}

func compactSessionSummary(text string, maxRunes int) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func (s *Server) cancelAgentSession(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	principal, err := s.authorizeAgentSession(w, r, c, true)
	if err != nil {
		return err
	}
	view, err := s.readAgentSession(r, c.ItemID)
	if err != nil {
		return err
	}
	if !s.agentSessions.native {
		if view.OwnerDigest != principal || !s.sessionAllowsAgentTurn(r.Context(), view) {
			return ErrForbidden
		}
		if view.Session.Binding != nil {
			if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
				return err
			}
		}
	} else if view.Session.Binding != nil {
		if err := s.authorizeBoundSession(view, principal, c.Role, ActSessionSend); err != nil {
			return err
		}
	}
	cancelled := s.agentSessions.cancelRun(view.Session.ID)
	if !cancelled && view.Active != "" && !s.agentSessions.isInFlight(view.Session.ID) {
		// 进程内无在途协程但账本仍停在活动轮次（例如队列尚未接管）：直接落取消状态解锁会话。
		if err := s.finishAgentSessionTurn(r.Context(), view.Session.ID, view.Active, store.FactSessionTurnFailed,
			store.SessionTurnFailure{MessageID: view.Active, Code: "SESSION_TURN_CANCELLED", Unknown: false}); err == nil {
			cancelled = true
			projectID := ""
			if view.Session.Binding != nil {
				projectID = view.Session.Binding.ProjectID
			}
			s.notifyNativeSession(view.Session.ID, projectID, "session.turn.cancelled", map[string]any{"turnId": view.Active})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": cancelled})
	return nil
}

// commitAgentSessionTurn 提交一轮单轮转录，并容忍执行期间账本被同轮工具写入推进。
//
// 为什么需要重试：原生执行器在一轮里会落工具证据、甚至在对话里建项目后补绑（#IL31O0），
// 这些事实都写在同一本会话账本上；入队时读到的序号在提交转录时已经过期是正常情况，
// 不是并发写冲突。这里每次重读最新序号并确认「这条 turnID 还没提交」，再提交一次；
// 已经提交过（别的进程赢了）就直接读回它，保持「同一轮只落一条转录」的语义。
func (s *Server) commitAgentSessionTurn(ctx context.Context, sessionID, actor string, turn store.SessionTurn) (store.Fact, error) {
	for ctx.Err() == nil {
		view, err := s.loadAgentSession(ctx, sessionID)
		if err != nil {
			return store.Fact{}, err
		}
		for _, record := range view.Turns {
			if record.ID == turn.ID {
				// 已有同 ID 转录：以账本里那条事实为准，不覆盖已提交内容。
				// 它与本次候选的正文引用可能不同（并发赢家的输入先提交），由调用方的既有核对处理。
				payload, err := json.Marshal(record.SessionTurn)
				if err != nil {
					return store.Fact{}, err
				}
				return store.Fact{Type: store.FactSessionAppended, Seq: record.Seq, At: record.At,
					Actor: actor, OpID: "turn/" + turn.ID, Payload: payload}, nil
			}
		}
		f, err := s.Log.AppendOp(ctx, store.SessionLedger(sessionID), "turn/"+turn.ID, store.FactSessionAppended,
			actor, turn, store.AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, store.ErrSnapshotChanged) && !errors.Is(err, store.ErrAppendBusy) {
			return store.Fact{}, err
		}
	}
	return store.Fact{}, ctx.Err()
}
