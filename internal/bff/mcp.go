package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 锦程侧 MCP 服务器（Gitee #IL367H / #IL5Q0M）。
//
// 形态：WorkBuddy（客户机）作为 MCP 客户端，经自定义连接器**出站**连到锦程（服务器）。
// 服务器不读客户机文件、不要求入向端口，也不需要分发任何客户端程序。
//
// 本文件收口三件事：
//
//  1. 鉴权：默认签发平台级全项目令牌（scope="all"），同时向下兼容存量单项目令牌（scope="project"）。
//     服务端只保存 SHA-256 摘要（写进 Dapr 状态存储，不进账本），账本只落 id、作用域、绑定项目（单项目时）、
//     备注、掩码、创建人、时间与吊销状态；全项目令牌的最近推送项目（lastProject）落在独立 Dapr 偏好键上，
//     避免高频 BRD 推送污染 integrations 配置审计账本。
//  2. 令牌生命周期：生成 / 轮换 / 吊销是平台配置（签名会话 + ActConfig + SA），
//     落在 integrations 账本上，可重放。明文只在生成（或轮换）那一次的响应里出现一次。
//  3. 工具语义：六个工具复用既有项目投影与 BRD 路径——list_projects 仅列出已有活跃项目（不建项目），
//     写入沿用 saveBRD 同一条校验（validateBRDText）与版本线递增/落账形状，读取走 loadBRD 投影，
//     模板与体检直接复用 domain.BRDStandardTemplateMarkdown / AnalyzeBRDTemplate。

const (
	// mcpTokenDigestKeyPrefix 是「摘要 → 令牌」的反查格。请求只带令牌、不带项目，
	// 所以要按摘要直接找到「这是哪一把、权限范围是什么」。
	mcpTokenDigestKeyPrefix = "i3-mcp-token-d-"
	// mcpTokenPointerKeyPrefix 是「令牌 id → 当前摘要」的指针格。
	// 轮换与吊销要靠它找到旧摘要格去删；鉴权时也用它核对「这一把现在是不是还在用」，
	// 这样即使旧摘要格没删干净，轮换过的令牌也立即失效。
	mcpTokenPointerKeyPrefix = "i3-mcp-token-i-"
	// mcpTokenPrefKeyPrefix 是「令牌 id → 路由偏好」的独立状态键（记录全项目令牌的 lastProject）。
	// 轮换保留不删，吊销尽力清理；不写进 integrations 账本以免污染审计与引入 head 锁竞争。
	mcpTokenPrefKeyPrefix = "i3-mcp-token-pref-"

	// mcpTokenIDBytes 是令牌 id 的随机字节数。比其它实体的 2 字节长：
	// 令牌 id 会进账本 actor，也会被页面拿来轮换/吊销，撞号的代价比别的 id 大。
	mcpTokenIDBytes = 6

	// mcpTokenLabelMaxRunes 是令牌备注/持有人标签的字符数上限。
	mcpTokenLabelMaxRunes = 40
)

// DefaultMCPPath 是 MCP 端点默认路径（可用 I3_MCP_PATH 覆盖）。
const DefaultMCPPath = "/mcp"

// 分环境默认 MCP 基础地址：未配置生产对外地址时，生产环境显示「待定」。
const (
	DefaultMCPLocalBaseURL = "http://127.0.0.1:8080"
	DefaultMCPTestBaseURL  = "http://58.87.67.254:8080"
)

// MCPEnvironment 描述配置页可选环境及其对应的 MCP 端点。
type MCPEnvironment struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	BaseURL    string `json:"baseUrl"`
	Endpoint   string `json:"endpoint"`
	Configured bool   `json:"configured"`
}

// mcpDigestRecord 是反查格的载荷：只够回答「这把令牌是谁、作用域与绑定项目」，不含明文。
// 存量 Redis 记录缺少 Scope 字段时按 Proj != "" 自动归一化为 project，零迁移兼容。
type mcpDigestRecord struct {
	ID    string `json:"id"`
	Scope string `json:"scope,omitempty"`
	Proj  string `json:"proj,omitempty"`
}

// mcpPointerRecord 是 id → 摘要的指针格。摘要用 hex 存，便于比对。
type mcpPointerRecord struct {
	Digest string `json:"digest"`
	Scope  string `json:"scope,omitempty"`
	Proj   string `json:"proj,omitempty"`
}

// mcpTokenPrefRecord 是令牌的可变路由偏好（独立 Dapr State 键，不进账本）。
type mcpTokenPrefRecord struct {
	LastProject            string            `json:"lastProject,omitempty"`
	LastProjectName        string            `json:"lastProjectName,omitempty"`
	LastPushedAt           string            `json:"lastPushedAt,omitempty"`
	LastArtifact           string            `json:"lastArtifact,omitempty"`
	LastUnitsByProject     map[string]string `json:"lastUnitsByProject,omitempty"`
	LastUnitNamesByProject map[string]string `json:"lastUnitNamesByProject,omitempty"`
}

func effectiveMCPScope(scope, proj string) string {
	switch strings.TrimSpace(scope) {
	case store.MCPTokenScopeAll:
		return store.MCPTokenScopeAll
	case store.MCPTokenScopeProject:
		return store.MCPTokenScopeProject
	default:
		if strings.TrimSpace(proj) != "" {
			return store.MCPTokenScopeProject
		}
		return store.MCPTokenScopeAll
	}
}

func mcpDigest(token string) [sha256.Size]byte { return sha256.Sum256([]byte(token)) }

// 摘要格、指针格与偏好格都带账本前缀：同一套 Dapr 上跑多套账本（LEDGER_PREFIX）时，
// 令牌索引与偏好也必须隔开，否则 A 实例验到的摘要会指到 B 实例的令牌登记上。
func (s *Server) mcpDigestKey(digest [sha256.Size]byte) string {
	return s.Log.Ledger(mcpTokenDigestKeyPrefix + hex.EncodeToString(digest[:]))
}

func (s *Server) mcpPointerKey(id string) string {
	return s.Log.Ledger(mcpTokenPointerKeyPrefix + id)
}

func (s *Server) mcpPrefKey(id string) string {
	return s.Log.Ledger(mcpTokenPrefKeyPrefix + id)
}

// setStateWithETagCAS 用 GetState + ETag CAS 更新已存在或新建的 Dapr 状态键（最多重试 4 次）。
// 原因：internal/dapr/client.go 的 SetState 固定发 concurrency="first-write"，
// 真实 Dapr Redis 对已存在键传空 etag 可能触发 ErrConflict（见 internal/gitcred/gitcred.go:110）。
func (s *Server) setStateWithETagCAS(ctx context.Context, key string, mutate func(raw []byte) (any, error)) error {
	client, stateStore := s.Log.Client(), s.Log.StateStore()
	for range 4 {
		raw, etag, err := client.GetState(ctx, stateStore, key)
		if err != nil {
			return err
		}
		val, err := mutate(raw)
		if err != nil {
			return err
		}
		if _, err := client.SetState(ctx, stateStore, key, val, etag); err != nil {
			if errors.Is(err, dapr.ErrConflict) {
				continue
			}
			return err
		}
		return nil
	}
	return dapr.ErrConflict
}

func (s *Server) loadMCPTokenPref(ctx context.Context, tokenID string) (mcpTokenPrefRecord, error) {
	if strings.TrimSpace(tokenID) == "" {
		return mcpTokenPrefRecord{}, nil
	}
	raw, _, err := s.Log.Client().GetState(ctx, s.Log.StateStore(), s.mcpPrefKey(tokenID))
	if err != nil {
		return mcpTokenPrefRecord{}, err
	}
	if len(raw) == 0 {
		return mcpTokenPrefRecord{}, nil
	}
	var pref mcpTokenPrefRecord
	if err := json.Unmarshal(raw, &pref); err != nil {
		return mcpTokenPrefRecord{}, err
	}
	return pref, nil
}

func (s *Server) saveMCPTokenLastProject(ctx context.Context, tokenID, projectID, projectName string) error {
	tokenID = strings.TrimSpace(tokenID)
	projectID = strings.TrimSpace(projectID)
	if tokenID == "" || projectID == "" {
		return nil
	}
	return s.setStateWithETagCAS(ctx, s.mcpPrefKey(tokenID), func(raw []byte) (any, error) {
		var pref mcpTokenPrefRecord
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &pref)
		}
		pref.LastProject = projectID
		pref.LastProjectName = strings.TrimSpace(projectName)
		pref.LastArtifact = "brd"
		pref.LastPushedAt = nowStamp()
		return pref, nil
	})
}

func (s *Server) saveMCPTokenLastUnit(ctx context.Context, tokenID, projectID, projectName, unitID, unitName, artifact string, updateProject bool) error {
	tokenID = strings.TrimSpace(tokenID)
	projectID = strings.TrimSpace(projectID)
	unitID = strings.TrimSpace(unitID)
	if tokenID == "" || projectID == "" || unitID == "" {
		return nil
	}
	return s.setStateWithETagCAS(ctx, s.mcpPrefKey(tokenID), func(raw []byte) (any, error) {
		var pref mcpTokenPrefRecord
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &pref)
		}
		if pref.LastUnitsByProject == nil {
			pref.LastUnitsByProject = map[string]string{}
		}
		if pref.LastUnitNamesByProject == nil {
			pref.LastUnitNamesByProject = map[string]string{}
		}
		pref.LastUnitsByProject[projectID] = unitID
		if name := strings.TrimSpace(unitName); name != "" {
			pref.LastUnitNamesByProject[projectID] = name
		}
		if updateProject {
			pref.LastProject = projectID
			pref.LastProjectName = strings.TrimSpace(projectName)
		}
		pref.LastArtifact = strings.TrimSpace(artifact)
		pref.LastPushedAt = nowStamp()
		return pref, nil
	})
}

// newMCPToken 造一把令牌：可辨认的前缀 + 32 字节随机数的 base64url。
// 前缀只给人看（凭据出现在日志里时能一眼认出这是什么），不是安全性的一部分。
func newMCPToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "i3mcp_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

// newMCPTokenID 生成令牌 id（mt + 12 位十六进制）。
func newMCPTokenID() string {
	buf := make([]byte, mcpTokenIDBytes)
	_, _ = rand.Read(buf)
	return "mt" + hex.EncodeToString(buf)
}

// errMCPUnauthorized 表示鉴权没通过。所有原因都收敛到 401：
// MCP 客户端拿到 401 的反应是「令牌要重新配置」，这正是每一种失败要做的事。
var errMCPUnauthorized = errors.New("MCP 令牌无效")

// loadMCPTokens 读某个项目的令牌登记；proj 为空表示全部项目。
func (s *Server) loadMCPTokens(ctx context.Context, proj string) (*store.MCPTokensView, error) {
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectMCPTokens(facts, proj)
}

// authenticateMCP 校验 Authorization: Bearer <token>，返回令牌范围。
//
// 判定顺序：格式 → 摘要反查 → 指针核对（轮换后旧摘要格即使残留也失效）→
// 账本核对（吊销立即失效、项目以账本为准）。
// 全程只读，不落任何事实：一次没通过的鉴权不是一次调用。
func (s *Server) authenticateMCP(r *http.Request) (mcp.Scope, error) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return mcp.Scope{}, fmt.Errorf("%w：缺少 Authorization: Bearer <MCP 访问令牌>；"+
			"请在客户机 ~/.workbuddy/mcp.json（项目级/插件级为 .mcp.json）的 headers 里配置", errMCPUnauthorized)
	}
	digest := mcpDigest(token)
	client := s.Log.Client()
	stateStore := s.Log.StateStore()
	raw, _, err := client.GetState(r.Context(), stateStore, s.mcpDigestKey(digest))
	if err != nil {
		return mcp.Scope{}, err
	}
	if len(raw) == 0 {
		return mcp.Scope{}, fmt.Errorf("%w：令牌无法识别（写错、已轮换或已吊销），"+
			"请到 Ginloop「配置 · MCP 接入」重新生成", errMCPUnauthorized)
	}
	var rec mcpDigestRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" {
		return mcp.Scope{}, fmt.Errorf("%w：令牌索引损坏，请重新生成令牌", errMCPUnauthorized)
	}
	// 指针核对：轮换写的是同一个 id 的新摘要，旧摘要格可能还没删掉。
	rawPointer, _, err := client.GetState(r.Context(), stateStore, s.mcpPointerKey(rec.ID))
	if err != nil {
		return mcp.Scope{}, err
	}
	if len(rawPointer) == 0 {
		return mcp.Scope{}, fmt.Errorf("%w：令牌已被替换，请使用最新生成的令牌", errMCPUnauthorized)
	}
	var pointer mcpPointerRecord
	if err := json.Unmarshal(rawPointer, &pointer); err != nil || pointer.Digest == "" {
		return mcp.Scope{}, fmt.Errorf("%w：令牌索引损坏，请重新生成令牌", errMCPUnauthorized)
	}
	if !strings.EqualFold(pointer.Digest, hex.EncodeToString(digest[:])) {
		return mcp.Scope{}, fmt.Errorf("%w：令牌已被轮换，请使用最新生成的令牌", errMCPUnauthorized)
	}
	// 账本核对：吊销是账本事实，删索引格只是清理。事实还在时以事实为准。
	tokens, err := s.loadMCPTokens(r.Context(), "")
	if err != nil {
		return mcp.Scope{}, err
	}
	row, ok := tokens.MCPTokenByID(rec.ID)
	if !ok {
		return mcp.Scope{}, fmt.Errorf("%w：令牌没有登记记录，请重新生成", errMCPUnauthorized)
	}
	if row.Revoked {
		return mcp.Scope{}, fmt.Errorf("%w：令牌已吊销，请到 Ginloop「配置 · MCP 接入」重新生成", errMCPUnauthorized)
	}
	recScope := effectiveMCPScope(rec.Scope, rec.Proj)
	ptrScope := effectiveMCPScope(pointer.Scope, pointer.Proj)
	rowScope := row.EffectiveScope()
	if rowScope != recScope || ptrScope != recScope || row.Proj != rec.Proj || pointer.Proj != rec.Proj {
		return mcp.Scope{}, fmt.Errorf("%w：令牌索引与登记的范围不一致，请重新生成", errMCPUnauthorized)
	}
	scope := mcp.Scope{
		TokenID:         row.ID,
		TokenLabel:      row.Label,
		Mode:            rowScope,
		AllowedProjects: row.AllowedProjects,
		OwnerID:         row.OwnerID,
	}
	if pref, perr := s.loadMCPTokenPref(r.Context(), row.ID); perr == nil {
		if len(pref.LastUnitsByProject) > 0 {
			cp := make(map[string]string, len(pref.LastUnitsByProject))
			for k, v := range pref.LastUnitsByProject {
				cp[k] = v
			}
			scope.LastUnitsByProject = cp
		}
		if len(pref.LastUnitNamesByProject) > 0 {
			cp := make(map[string]string, len(pref.LastUnitNamesByProject))
			for k, v := range pref.LastUnitNamesByProject {
				cp[k] = v
			}
			scope.LastUnitNamesByProject = cp
		}
		if rowScope != store.MCPTokenScopeProject {
			scope.LastProject = strings.TrimSpace(pref.LastProject)
			scope.LastProjectName = strings.TrimSpace(pref.LastProjectName)
		}
	} else {
		slog.Warn("mcp.pref.load", "tokenId", row.ID, "err", perr)
	}
	if rowScope == store.MCPTokenScopeProject {
		scope.Project = row.Proj
		scope.ProjectName = s.mcpProjectName(r.Context(), row.Proj)
		scope.BRDPageURL = s.mcpBRDPageURL(row.Proj)
	}
	return scope, nil
}

// mcpProjectName 查出令牌绑定项目在页面上可见的名称，供防误推校验与人话回执使用。
func (s *Server) mcpProjectName(ctx context.Context, project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	pv, err := s.loadProjects(ctx)
	if err != nil || pv == nil {
		return ""
	}
	if row, ok := pv.ProjectByID(project); ok && strings.TrimSpace(row.Name) != "" {
		return strings.TrimSpace(row.Name)
	}
	return ""
}

// mcpBRDPageURL 拼出该项目 BRD 页面的入口地址：已配 I3_PUBLIC_URL 给完整 URL，否则给相对路径。
func (s *Server) mcpBRDPageURL(project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	rel := "/?view=brd&project=" + url.QueryEscape(project)
	if base := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/"); base != "" {
		return base + rel
	}
	return rel
}

// mcpArtifactPageURL 拼出指定项目下指定交付单元 PRD / AT 方案页直达地址。
func (s *Server) mcpArtifactPageURL(project, unit, artifact string) string {
	project = strings.TrimSpace(project)
	unit = strings.TrimSpace(unit)
	artifact = strings.ToLower(strings.TrimSpace(artifact))
	if project == "" || unit == "" || artifact == "" {
		return ""
	}
	rel := "/?view=plan&project=" + url.QueryEscape(project) +
		"&unit=" + url.QueryEscape(unit) +
		"&artifact=" + url.QueryEscape(artifact)
	if base := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/"); base != "" {
		return base + rel
	}
	return rel
}

// mcpProtoPageURL 拼出指定项目下指定交付单元原型页直达地址。
func (s *Server) mcpProtoPageURL(project, unit string) string {
	project = strings.TrimSpace(project)
	unit = strings.TrimSpace(unit)
	if project == "" || unit == "" {
		return ""
	}
	rel := "/?view=proto&project=" + url.QueryEscape(project) +
		"&unit=" + url.QueryEscape(unit)
	if base := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/"); base != "" {
		return base + rel
	}
	return rel
}

// mcpHandler 是 POST <I3_MCP_PATH>（默认 /mcp）。
//
// 鉴权先于协议处理：401 的响应体仍是 JSON-RPC 错误对象，
// 客户端一眼能看出「这是令牌的问题」，而不是「服务端坏了」。
func (s *Server) mcpHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		mcp.WriteHTTPError(w, http.StatusMethodNotAllowed, "MCP 端点只接受 POST（JSON-RPC over HTTP）")
		return
	}
	scope, err := s.authenticateMCP(r)
	if err != nil {
		if errors.Is(err, errMCPUnauthorized) {
			mcp.WriteHTTPError(w, http.StatusUnauthorized, err.Error())
			return
		}
		mcp.WriteHTTPError(w, http.StatusServiceUnavailable, "读取 MCP 令牌失败："+err.Error())
		return
	}
	s.mcpServer(scope).Handle(w, r, scope)
}

// mcpServer 给协议层装上工具实现。结构里只有指针与令牌 ID，
// 每次请求新建是廉价的；项目与 BRD 状态一律从账本现读，不在服务实例上缓存单项目信息。
func (s *Server) mcpServer(scope mcp.Scope) *mcp.Server {
	return &mcp.Server{
		Service: &mcpBRDService{
			s:       s,
			tokenID: scope.TokenID,
		},
		Version: s.MCPVersion,
	}
}

// MCPPath 是 MCP 端点的实际路径。
func (s *Server) MCPPath() string {
	if s.mcpPath != "" {
		return s.mcpPath
	}
	return DefaultMCPPath
}

// NormalizeMCPPath 把环境变量里给的路径规范成「以 / 开头、无尾斜杠」。
// 配错时返回错误而不是悄悄回落默认值：让部署方知道自己的配置没生效。
func NormalizeMCPPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return DefaultMCPPath, nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("I3_MCP_PATH 必须以 / 开头，实际是 %q", raw)
	}
	if strings.ContainsAny(p, "? #") {
		return "", fmt.Errorf("I3_MCP_PATH 不能带查询串或片段，实际是 %q", raw)
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", errors.New("I3_MCP_PATH 不能是根路径 /")
	}
	return p, nil
}

// ConfigureMCP 装配端点路径；ma 为空时用默认路径。
func (s *Server) ConfigureMCP(rawPath string) error {
	p, err := NormalizeMCPPath(rawPath)
	if err != nil {
		return err
	}
	s.mcpPath = p
	return nil
}

// ---------- 工具实现 ----------

// mcpBRDService 是六个工具的实现，复用既有项目投影与 BRD 读写、标准模板与解析校验路径。
type mcpBRDService struct {
	s       *Server
	tokenID string
}

// mcpActor 是工具写账时用的操作者名：来源 + 令牌 id。
// 令牌 id 进 actor 让「哪一台客户机写的」可追，同时不暴露令牌本身。
func mcpActor(source, tokenID string) string {
	if source == "" {
		source = domain.SourceWorkBuddy
	}
	if tokenID == "" {
		return source
	}
	return source + " · " + tokenID
}

// ListProjects 列出所有已登记的活跃（未归档）项目（按最近新建靠前的稳定顺序），供 list_projects 与项目路由使用。
func (m *mcpBRDService) ListProjects(ctx context.Context, _ string) ([]mcp.ProjectSummary, error) {
	pv, err := m.s.loadProjects(ctx)
	if err != nil {
		return nil, err
	}
	unitFacts, err := m.s.sharedLog().Load(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	wsNames := make(map[string]string, len(pv.Workspaces))
	for _, ws := range pv.Workspaces {
		wsNames[ws.ID] = strings.TrimSpace(ws.Name)
	}
	out := make([]mcp.ProjectSummary, 0, len(pv.Projects))
	// 逆序输出：最近新建的项目排最前，贴合「先在锦程建项目 → 立刻切 WorkBuddy 推送」的高频路径。
	for i := len(pv.Projects) - 1; i >= 0; i-- {
		p := pv.Projects[i]
		if p.Archived {
			continue
		}
		summary := mcp.ProjectSummary{
			ID:            p.ID,
			Name:          strings.TrimSpace(p.Name),
			WorkspaceID:   p.Ws,
			WorkspaceName: wsNames[p.Ws],
			BRDPageURL:    m.s.mcpBRDPageURL(p.ID),
		}
		if brd, berr := store.ProjectBRD(unitFacts, p.ID); berr == nil && len(brd.Vers) > 0 {
			summary.LatestBRDVersion = brd.V
			summary.BRDStatus = brd.St
		}
		out = append(out, summary)
	}
	return out, nil
}

// LookupProject 按 ID 或项目名在全量项目（含已归档）中查找，便于在活跃项目 0 命中时区分「已归档」与「不存在」。
func (m *mcpBRDService) LookupProject(ctx context.Context, idOrName string) (mcp.ProjectLookup, error) {
	idOrName = strings.TrimSpace(idOrName)
	if idOrName == "" {
		return mcp.ProjectLookup{}, nil
	}
	pv, err := m.s.loadProjects(ctx)
	if err != nil {
		return mcp.ProjectLookup{}, err
	}
	for _, p := range pv.Projects {
		if p.ID == idOrName {
			return mcp.ProjectLookup{
				Found:    true,
				Archived: p.Archived,
				Project: mcp.ProjectSummary{
					ID:         p.ID,
					Name:       strings.TrimSpace(p.Name),
					BRDPageURL: m.s.mcpBRDPageURL(p.ID),
				},
			}, nil
		}
	}
	for _, p := range pv.Projects {
		if strings.EqualFold(strings.TrimSpace(p.Name), idOrName) || mcp.ProjectNameMatches(idOrName, p.Name) {
			return mcp.ProjectLookup{
				Found:    true,
				Archived: p.Archived,
				Project: mcp.ProjectSummary{
					ID:         p.ID,
					Name:       strings.TrimSpace(p.Name),
					BRDPageURL: m.s.mcpBRDPageURL(p.ID),
				},
			}, nil
		}
	}
	return mcp.ProjectLookup{}, nil
}

// RecordLastProject 在 submit_brd_draft 成功后更新本令牌的最近推送项目偏好。
func (m *mcpBRDService) RecordLastProject(ctx context.Context, projectID, projectName string) error {
	if err := m.s.saveMCPTokenLastProject(ctx, m.tokenID, projectID, projectName); err != nil {
		slog.Warn("mcp.pref.save", "tokenId", m.tokenID, "project", projectID, "err", err)
		return err
	}
	return nil
}

// requireProject 校验目标项目存在且未归档；保留老账本 DefaultProject 在尚未登记 projects 账本时的兼容特例。
func (m *mcpBRDService) requireProject(ctx context.Context, project string) error {
	project = strings.TrimSpace(project)
	if project == "" {
		return fmt.Errorf("%w：缺少 project（项目 id）", errBadRequest)
	}
	pv, err := m.s.loadProjects(ctx)
	if err != nil {
		return err
	}
	if row, ok := pv.ProjectByID(project); ok {
		if row.Archived {
			name := strings.TrimSpace(row.Name)
			if name == "" {
				name = project
			}
			return fmt.Errorf("%w：项目「%s」（%s）已归档，无法经 MCP 操作，请先在 Ginloop 恢复该项目", errBadRequest, name, project)
		}
		return nil
	}
	if project == store.DefaultProject {
		return nil
	}
	return fmt.Errorf("%w：项目 %s 不存在", errNotFound, project)
}

func (m *mcpBRDService) ListBRDVersions(ctx context.Context, project string) ([]mcp.VersionSummary, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return nil, err
	}
	v, err := m.s.loadBRD(ctx, project)
	if err != nil {
		return nil, err
	}
	out := make([]mcp.VersionSummary, 0, len(v.Vers))
	for _, ver := range v.Vers {
		out = append(out, mcp.VersionSummary{
			V: ver.V, St: ver.St, Source: brdSourceOf(ver), By: ver.By, At: ver.At,
			ConfirmedBy: ver.ConfirmedBy, ConfirmedAt: ver.ConfirmedAt,
			Words:    brdWords(ver.Text),
			External: externalRefOf(ver.External),
		})
	}
	return out, nil
}

func (m *mcpBRDService) GetBRDVersion(ctx context.Context, project, version string) (mcp.VersionText, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return mcp.VersionText{}, err
	}
	v, err := m.s.loadBRD(ctx, project)
	if err != nil {
		return mcp.VersionText{}, err
	}
	version = strings.TrimSpace(version)
	if version == "" {
		// 协议层已经拦住缺版本号；这里再判一次是为了让服务层单独被调用时也能说清楚。
		return mcp.VersionText{}, fmt.Errorf("%w：缺少 version（如 v0.1）", errBadRequest)
	}
	found := v.Version(version)
	if found == nil {
		return mcp.VersionText{}, fmt.Errorf("%w：项目 %s 没有 BRD 版本 %s", errNotFound, project, version)
	}
	if len(found.Text) > brdTextLimit {
		// 超限明确报错，不截断：截断的 Markdown 交给 AI 会被当成完整需求。
		return mcp.VersionText{}, fmt.Errorf("%w：BRD %s 正文 %d 字节，超过 %d 字节上限，无法经 MCP 返回",
			errTooLarge, version, len(found.Text), brdTextLimit)
	}
	return mcp.VersionText{
		V: found.V, St: found.St, Source: brdSourceOf(*found),
		Words: brdWords(found.Text), Text: found.Text,
	}, nil
}

// SubmitBRDDraft 落一版草稿。
//
// 写入沿用与 saveBRD 一致的那一套：validateBRDText 校验、brdNoteLimit 量说明长度、
// nextBRDVersion 递增版本号、brdSavedPayload 的落账形状、appendBRDDraft 同款的
// 「超 512 KiB 转 base64」与 CAS 重试、落链后的 SSE 通知。本方法不复制任何一条校验。
//
// 幂等：externalId + externalVersion 同时给出时，同一对已经落过就返回那一版并标
// unchanged=true，不产生第二版。键是「通道(mcp) + 外部 id + 外部版本」，
// 与 #IL2RJ7 连接器拉取的幂等口径一致（那里还多带一个 connectorId）。
//
// 只落草稿：这里不写 brd.confirmed。确认是人的动作。
func (m *mcpBRDService) SubmitBRDDraft(ctx context.Context, project string, in mcp.DraftInput) (mcp.DraftResult, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return mcp.DraftResult{}, err
	}
	if err := validateBRDText(in.Text); err != nil {
		return mcp.DraftResult{}, err
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = domain.SourceWorkBuddy
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "WorkBuddy 经 MCP 提交草稿"
	}
	if encoded, err := json.Marshal(note); err == nil && len(encoded) > brdNoteLimit {
		return mcp.DraftResult{}, fmt.Errorf("%w：保存说明过长", errTooLarge)
	}
	externalID := strings.TrimSpace(in.ExternalID)
	externalVersion := strings.TrimSpace(in.ExternalVersion)
	if (externalID == "") != (externalVersion == "") {
		return mcp.DraftResult{}, fmt.Errorf("%w：externalId 与 externalVersion 需要同时提供", errBadRequest)
	}
	actor := mcpActor(source, m.tokenID)
	projectName := m.s.mcpProjectName(ctx, project)
	brdPageURL := m.s.mcpBRDPageURL(project)

	for range 8 {
		facts, err := m.s.sharedLog().Load(ctx, unitsLog)
		if err != nil {
			return mcp.DraftResult{}, err
		}
		cur, err := store.ProjectBRD(facts, project)
		if err != nil {
			return mcp.DraftResult{}, err
		}
		if externalID != "" {
			if prev, same := submittedVersion(cur, externalID, externalVersion); same {
				msg := fmt.Sprintf("已是最新：外部文档 %s 版本 %s 已落为 %s，本次未新增",
					externalID, externalVersion, prev.V)
				if projectName != "" {
					msg = fmt.Sprintf("已是最新：项目「%s」的外部文档 %s 版本 %s 已落为 %s，本次未新增",
						projectName, externalID, externalVersion, prev.V)
				}
				return mcp.DraftResult{
					Project: project, ProjectName: projectName, V: prev.V, Unchanged: true,
					Source: brdSourceOf(prev), External: externalRefOf(prev.External),
					TemplateCheck: draftTemplateSummaryOf(prev.Text, prev.V),
					BRDPageURL:    brdPageURL,
					Message:       msg,
				}, nil
			}
		}
		version := nextBRDVersion(cur)
		var external *store.BRDExternal
		if externalID != "" {
			external = &store.BRDExternal{ConnectorID: mcpExternalSource, ID: externalID,
				Version: externalVersion, ReadAt: nowStamp()}
		}
		at := nowStamp()
		payload := newBRDSavedPayload(project, version, at, actor, domain.StDraft, brdDraft{
			Text: in.Text, Note: note, Source: source, External: external,
		})
		_, err = m.s.sharedLog().Append(ctx, unitsLog, store.FactBRDSaved, actor, payload,
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return mcp.DraftResult{}, err
		}
		m.s.publish(unitsLog, store.FactBRDSaved, map[string]any{"proj": project, "v": version, "source": source})
		msg := fmt.Sprintf("已新增草稿 %s（未确认；确认请在 Ginloop 页面完成）", version)
		if projectName != "" {
			msg = fmt.Sprintf("已为项目「%s」新增草稿 %s（未确认；确认请在 Ginloop 页面完成）", projectName, version)
		}
		return mcp.DraftResult{
			Project: project, ProjectName: projectName, V: version, Unchanged: false, Source: source,
			External:      externalRefOf(external),
			TemplateCheck: draftTemplateSummaryOf(in.Text, version),
			BRDPageURL:    brdPageURL,
			Message:       msg,
		}, nil
	}
	return mcp.DraftResult{}, store.ErrAppendBusy
}

func draftTemplateSummaryOf(text, file string) *mcp.DraftTemplateSummary {
	rep := domain.AnalyzeBRDTemplate(text, domain.BRDParseOptions{File: strings.TrimSpace(file)})
	return &mcp.DraftTemplateSummary{
		Ready:      rep.Ready,
		Complete:   rep.Complete,
		PBCLocked:  rep.PBCLocked,
		IssueCount: len(rep.Issues),
		Summary:    rep.Summary,
		Counts: mcp.DraftTemplateCounts{
			Requirements:    rep.Counts.Requirements,
			Actors:          rep.Counts.Actors,
			ExternalSystems: rep.Counts.ExternalSystems,
			PBCBoundaries:   rep.Counts.PBCBoundaries,
			Scenarios:       rep.Counts.Scenarios,
			BusinessRules:   rep.Counts.BusinessRules,
			OpenQuestions:   rep.Counts.OpenQuestions,
		},
		MissingRequired:    rep.MissingRequired,
		MissingRecommended: rep.MissingRecommended,
	}
}

// GetBRDTemplate 只读返回锦程标准 BRD 模板与章节规范（复用 domain 单一来源，不写账本）。
func (m *mcpBRDService) GetBRDTemplate(_ context.Context, projectName string) (mcp.TemplateDoc, error) {
	specs := domain.BRDStandardTemplateSections()
	sections := make([]mcp.TemplateSection, 0, len(specs))
	for _, sp := range specs {
		sections = append(sections, mcp.TemplateSection{
			Key:      sp.Key,
			Heading:  sp.Heading,
			Title:    sp.Title,
			Required: sp.Required,
			Level:    sp.Level,
			Purpose:  sp.Purpose,
			Example:  sp.Example,
		})
	}
	return mcp.TemplateDoc{
		Version:  domain.BRDStandardTemplateVersion,
		Filename: domain.BRDStandardTemplateFilename,
		Markdown: domain.BRDStandardTemplateMarkdown(projectName),
		Sections: sections,
	}, nil
}

// CheckBRDTemplate 按标准模板执行纯只读确定性解析检查（不写账本）。
// 复用与 BRD 保存/上传一致的 UTF-8、NUL 字节、非空与 1 MiB 硬限制。
func (m *mcpBRDService) CheckBRDTemplate(_ context.Context, text, file string) (any, error) {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, fmt.Errorf("%w：BRD 必须是合法 UTF-8 Markdown 文本且不能包含 NUL 字节", errBadRequest)
	}
	if err := validateBRDText(text); err != nil {
		return nil, err
	}
	return domain.AnalyzeBRDTemplate(text, domain.BRDParseOptions{File: strings.TrimSpace(file)}), nil
}

// mcpExternalSource 是 MCP 提交落进 BRDExternal.ConnectorID 的来源标记。
// 它只回答「这份外部出处是哪条通道写的」，与连接器 id 共用同一个字段，
// 但不会与任何连接器 id 冲突（连接器 id 以 cx 开头）。
const mcpExternalSource = "mcp"

// submittedVersion 找同一外部 id + 同一外部版本已经落过的那一版（幂等键）。
func submittedVersion(cur *store.BRDView, externalID, externalVersion string) (store.BRDVersion, bool) {
	for i := len(cur.Vers) - 1; i >= 0; i-- {
		v := cur.Vers[i]
		if v.External == nil {
			continue
		}
		if v.External.ConnectorID == mcpExternalSource && v.External.ID == externalID &&
			v.External.Version == externalVersion {
			return v, true
		}
	}
	return store.BRDVersion{}, false
}

func externalRefOf(e *store.BRDExternal) *mcp.ExternalRef {
	if e == nil {
		return nil
	}
	return &mcp.ExternalRef{Source: e.ConnectorID, ID: e.ID, Version: e.Version, ReadAt: e.ReadAt}
}

// brdSourceOf 补出这一版的来源：老账本没有 source 字段时按旧口径回落
// （有 file 是「手动上传」，没有是「手动编辑」），与 brdDraft 的判断同一处口径。
func brdSourceOf(v store.BRDVersion) string {
	if v.Source != "" {
		return v.Source
	}
	if v.File != "" {
		return domain.SourceManualUpload
	}
	return domain.SourceManual
}

func brdWords(text string) int { return len([]rune(text)) }

// ---------- 令牌管理（配置页动作） ----------

// mcpTokenConfigRole 判「平台配置」：签名会话 + ActConfig + SA，与连接器登记同一口径。
func mcpTokenConfigRole(c reqCtx) error { return connectorConfigRole(c) }

// mcpTokenReadRole 判读列表：与连接器读列表一致，PA / SA 可读。
func mcpTokenReadRole(c reqCtx) error { return connectorReadRole(c) }

// mcpTokenRow 是给页面的令牌行：只有掩码，没有摘要与明文。
func mcpTokenRow(t store.MCPToken, pv *store.ProjectsView, uv *store.UnitsView, pref *mcpTokenPrefRecord) map[string]any {
	scope := t.EffectiveScope()
	row := map[string]any{
		"id":        t.ID,
		"scope":     scope,
		"proj":      t.Proj,
		"label":     t.Label,
		"mask":      t.Mask,
		"by":        t.By,
		"at":        t.At,
		"revoked":   t.Revoked,
		"revokedBy": t.RevokedBy,
		"revokedAt": t.RevokedAt,
	}
	activeProj := ""
	if scope == store.MCPTokenScopeProject && t.Proj != "" {
		activeProj = t.Proj
		if pv != nil {
			if p, ok := pv.ProjectByID(t.Proj); ok {
				row["projName"] = strings.TrimSpace(p.Name)
				row["projArchived"] = p.Archived
			}
		}
	}
	if scope == store.MCPTokenScopeAll && pref != nil && strings.TrimSpace(pref.LastProject) != "" {
		lastID := strings.TrimSpace(pref.LastProject)
		activeProj = lastID
		lastName := strings.TrimSpace(pref.LastProjectName)
		lastArchived := false
		lastValid := false
		if pv != nil {
			if p, ok := pv.ProjectByID(lastID); ok {
				if strings.TrimSpace(p.Name) != "" {
					lastName = strings.TrimSpace(p.Name)
				}
				lastArchived = p.Archived
				lastValid = !p.Archived
			}
		}
		row["lastProject"] = lastID
		row["lastProjectName"] = lastName
		row["lastProjectArchived"] = lastArchived
		row["lastProjectValid"] = lastValid
		row["lastPushedAt"] = pref.LastPushedAt
	}
	if pref != nil {
		if pref.LastArtifact != "" {
			row["lastArtifact"] = pref.LastArtifact
		}
		if pref.LastPushedAt != "" && row["lastPushedAt"] == nil {
			row["lastPushedAt"] = pref.LastPushedAt
		}
		if activeProj != "" && len(pref.LastUnitsByProject) > 0 {
			if unitID := strings.TrimSpace(pref.LastUnitsByProject[activeProj]); unitID != "" {
				unitName := strings.TrimSpace(pref.LastUnitNamesByProject[activeProj])
				unitValid := false
				if uv != nil {
					for _, u := range uv.Units {
						if u.ID == unitID && u.Proj == activeProj {
							if strings.TrimSpace(u.Name) != "" {
								unitName = strings.TrimSpace(u.Name)
							}
							unitValid = true
							break
						}
					}
				}
				row["lastUnit"] = unitID
				row["lastUnitName"] = unitName
				row["lastUnitValid"] = unitValid
			}
		}
	}
	return row
}

// mcpTokensRead 是 GET /api/integrations/mcp（proj 可选：留空查全部平台与存量令牌，传 ?proj= 保留兼容过滤）。
func (s *Server) mcpTokensRead(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := mcpTokenReadRole(c); err != nil {
		return err
	}
	project := strings.TrimSpace(r.URL.Query().Get("proj"))
	view, err := s.loadMCPTokens(r.Context(), project)
	if err != nil {
		return err
	}
	pv, _ := s.loadProjects(r.Context())
	uv, _ := s.loadUnits(r.Context())
	rows := make([]map[string]any, 0, len(view.List))
	for _, t := range view.List {
		var prefPtr *mcpTokenPrefRecord
		if !t.Revoked {
			if pref, perr := s.loadMCPTokenPref(r.Context(), t.ID); perr == nil &&
				(pref.LastProject != "" || len(pref.LastUnitsByProject) > 0) {
				p := pref
				prefPtr = &p
			}
		}
		rows = append(rows, mcpTokenRow(t, pv, uv, prefPtr))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project":       project,
		"defaultScope":  store.MCPTokenScopeAll,
		"tokens":        rows,
		"endpoint":      s.mcpEndpoint(),
		"publicUrl":     s.PublicURL,
		"publicUrlEnv":  "I3_PUBLIC_URL",
		"mcpPath":       s.MCPPath(),
		"mcpPathEnv":    "I3_MCP_PATH",
		"protocols":     mcp.SupportedProtocolVersions,
		"integration":   mcpIntegrationNote(),
		"environments":  s.mcpEnvironments(),
		"configExample": s.mcpConfigExample("Bearer <MCP 访问令牌>"),
	})
	return nil
}

// isLocalOrTestPublicURL 判断 I3_PUBLIC_URL 是否指向本地回环或测试环境，
// 避免把本地/测试地址误填到生产环境槽位。
func isLocalOrTestPublicURL(raw string) bool {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return false
	}
	if strings.EqualFold(base, DefaultMCPLocalBaseURL) || strings.EqualFold(base, DefaultMCPTestBaseURL) {
		return true
	}
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "58.87.67.254"
}

// mcpEnvironments 返回本地、测试环境、生产环境三组预设端点。
// 若服务端显式配置了非本地/非测试的 I3_PUBLIC_URL，自动填入生产环境；否则生产环境为待定（configured=false）。
func (s *Server) mcpEnvironments() []MCPEnvironment {
	path := s.MCPPath()
	pubBase := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/")
	prodBase, prodEndpoint, prodConfigured := "", "", false
	if pubBase != "" && !isLocalOrTestPublicURL(pubBase) {
		prodBase = pubBase
		prodEndpoint = pubBase + path
		prodConfigured = true
	}
	return []MCPEnvironment{
		{
			Key:        "local",
			Label:      "本地",
			BaseURL:    DefaultMCPLocalBaseURL,
			Endpoint:   DefaultMCPLocalBaseURL + path,
			Configured: true,
		},
		{
			Key:        "test",
			Label:      "测试环境",
			BaseURL:    DefaultMCPTestBaseURL,
			Endpoint:   DefaultMCPTestBaseURL + path,
			Configured: true,
		},
		{
			Key:        "prod",
			Label:      "生产环境",
			BaseURL:    prodBase,
			Endpoint:   prodEndpoint,
			Configured: prodConfigured,
		},
	}
}

// mcpEndpoint 是部署方显式配置的对外端点（未配 I3_PUBLIC_URL 时返回空串）。
func (s *Server) mcpEndpoint() string {
	base := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/")
	if base == "" {
		return ""
	}
	return base + s.MCPPath()
}

// mcpConfigExample 给一段能直接粘进 WorkBuddy ~/.workbuddy/mcp.json 的片段。
// 未配对外地址时默认使用本地环境地址，不再输出占位域名。
func (s *Server) mcpConfigExample(authHeader string) string {
	endpoint := s.mcpEndpoint()
	if endpoint == "" {
		endpoint = DefaultMCPLocalBaseURL + s.MCPPath()
	}
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"ginloop": map[string]any{
				"type": "http",
				"url":  endpoint,
				// WorkBuddy 5.12.3 / 5.13.2 运行时（hasStaticAuthorization / StreamableHTTPClientTransport）
				// 要求 mcp.json 的 headers 为普通键值对象；数组格式 [{name,value}] 会导致静态鉴权失效或报错。
				"headers": map[string]string{"Authorization": authHeader},
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b)
}

func mcpIntegrationNote() string {
	return "WorkBuddy 主动连到 Ginloop：客户机上的 WorkBuddy 用自定义连接器（HTTP MCP）出站访问 Ginloop 的 " +
		"MCP 端点（默认 /mcp）；默认签发平台级全项目令牌（1 人 1 把覆盖全部已有项目，兼容存量单项目令牌），" +
		"服务器不读客户机文件、不要求客户机开入向端口；需客户机与服务器网络可达。"
}

// mcpTokenInput 是生成 / 轮换的请求体。
type mcpTokenInput struct {
	// Scope 可选："all"（默认，平台级全项目）| "project"（单项目受限）。
	// 向下兼容：未传 Scope 但传了非空 Project 时自动归一为 "project"。
	Scope   string `json:"scope"`
	Project string `json:"project"`
	// Label 可选：备注或持有人标签（如「张三 · MacBook」），最多 40 字。
	Label string `json:"label"`
	// TokenID 只在轮换时给。轮换 = 同一把令牌换新值：旧的立即失效，页面上还是那一行，偏好保留。
	TokenID string `json:"tokenId"`
}

// mcpTokenIssue 是 POST /api/integrations/mcp/tokens：生成或轮换。
//
// 轮换的语义：同 id 上把新摘要写进反查格与指针格（ETag CAS），再删旧摘要格；
// 旧令牌立刻失效（鉴权核对指针，不依赖删除是否成功），同时保留 i3-mcp-token-pref-<id> 路由偏好。
// 落一条 mcp.token.issued（同 id 的新掩码）——账本保留历史事实，投影只显示当前掩码。
func (s *Server) mcpTokenIssue(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := mcpTokenConfigRole(c); err != nil {
		return err
	}
	var in mcpTokenInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	label := strings.TrimSpace(in.Label)
	if len([]rune(label)) > mcpTokenLabelMaxRunes {
		return fmt.Errorf("%w：令牌备注不能超过 %d 字", errBadRequest, mcpTokenLabelMaxRunes)
	}
	view, err := s.loadMCPTokens(r.Context(), "")
	if err != nil {
		return err
	}

	tokenID := strings.TrimSpace(in.TokenID)
	rotating := tokenID != ""
	var scope, project string
	var existing store.MCPToken
	if rotating {
		var ok bool
		existing, ok = view.MCPTokenByID(tokenID)
		if !ok {
			return fmt.Errorf("%w：令牌 %s 不存在，不能轮换", errBadRequest, tokenID)
		}
		if existing.Revoked {
			return fmt.Errorf("%w：令牌 %s 已吊销，不能轮换；请新生成一把", errBadRequest, tokenID)
		}
		inProj := strings.TrimSpace(in.Project)
		if inProj != "" && existing.Proj != inProj {
			return fmt.Errorf("%w：令牌 %s 属于项目 %s，不能给项目 %s 轮换",
				errBadRequest, tokenID, existing.Proj, inProj)
		}
		scope = existing.EffectiveScope()
		project = existing.Proj
		if label == "" {
			label = existing.Label
		}
	} else {
		scope = strings.TrimSpace(in.Scope)
		project = strings.TrimSpace(in.Project)
		if scope == "" {
			if project != "" {
				scope = store.MCPTokenScopeProject
			} else {
				scope = store.MCPTokenScopeAll
			}
		}
		switch scope {
		case store.MCPTokenScopeAll:
			if project != "" {
				return fmt.Errorf("%w：全项目令牌不能同时绑定单个项目（project 请留空）", errBadRequest)
			}
		case store.MCPTokenScopeProject:
			if project == "" {
				return fmt.Errorf("%w：单项目令牌请指定项目（project）", errBadRequest)
			}
			if project != store.DefaultProject {
				if err := s.requireBRDProject(r.Context(), project); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%w：令牌作用域（scope）只能是 all 或 project", errBadRequest)
		}
		tokenID = newMCPTokenID()
	}

	plain, err := newMCPToken()
	if err != nil {
		return err
	}
	digest := mcpDigest(plain)
	digestHex := hex.EncodeToString(digest[:])
	client, stateStore := s.Log.Client(), s.Log.StateStore()

	// 先写反查格与指针格，再落账本事实：反过来会有一段「账本说发了、令牌却验不过」的窗口。
	// 指针格走 ETag CAS，避免真实 Dapr Redis first-write 对已存在键报冲突。
	if _, err := client.SetState(r.Context(), stateStore, s.mcpDigestKey(digest),
		mcpDigestRecord{ID: tokenID, Scope: scope, Proj: project}, ""); err != nil {
		return err
	}
	var oldDigest string
	if err := s.setStateWithETagCAS(r.Context(), s.mcpPointerKey(tokenID), func(raw []byte) (any, error) {
		if len(raw) > 0 {
			var old mcpPointerRecord
			if json.Unmarshal(raw, &old) == nil {
				oldDigest = old.Digest
			}
		}
		return mcpPointerRecord{Digest: digestHex, Scope: scope, Proj: project}, nil
	}); err != nil {
		return err
	}
	if oldDigest != "" && !strings.EqualFold(oldDigest, digestHex) {
		// 删旧反查格是清理；即使失败，鉴权的指针核对也让旧令牌失效。
		_ = client.DeleteState(r.Context(), stateStore, s.Log.Ledger(mcpTokenDigestKeyPrefix+strings.ToLower(oldDigest)))
	}

	rec := store.MCPToken{
		ID:              tokenID,
		Scope:           scope,
		Proj:            project,
		Label:           label,
		AllowedProjects: existing.AllowedProjects,
		OwnerID:         existing.OwnerID,
		Capabilities:    existing.Capabilities,
		Mask:            gitcred.Mask(plain),
		By:              c.Role.String(),
		At:              nowStamp(),
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog,
		store.FactMCPTokenIssued, c.Role.String(), rec); err != nil {
		return err
	}
	s.publish(integrationsLog, store.FactMCPTokenIssued,
		map[string]any{"id": tokenID, "scope": scope, "proj": project, "label": label, "rotated": rotating})
	// 明文只在这一个响应里出现一次。轮换时页面拿到的是新的那把，旧掩码留在账本里。
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": tokenID, "scope": scope, "proj": project, "label": label,
		"mask": rec.Mask, "token": plain, "rotated": rotating,
		"endpoint":      s.mcpEndpoint(),
		"configExample": s.mcpConfigExample("Bearer " + plain),
	})
	return nil
}

// mcpTokenRevoke 是 DELETE /api/integrations/mcp/tokens/{id}（proj 可选，传 ?proj= 时做旧兼容核对）。
//
// 吊销先落账本事实再删索引格与偏好格：事实是权威，删格只是清理。
// 已在账本里吊销过的重复调用直接返回当前状态（幂等），不重复落账。
func (s *Server) mcpTokenRevoke(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := mcpTokenConfigRole(c); err != nil {
		return err
	}
	id := strings.TrimSpace(r.PathValue("id"))
	project := strings.TrimSpace(r.URL.Query().Get("proj"))
	view, err := s.loadMCPTokens(r.Context(), project)
	if err != nil {
		return err
	}
	row, ok := view.MCPTokenByID(id)
	if !ok || (project != "" && row.Proj != project) {
		return fmt.Errorf("%w：令牌 %s 不存在", errNotFound, id)
	}
	pv, _ := s.loadProjects(r.Context())
	if row.Revoked {
		writeJSON(w, http.StatusOK, mcpTokenRow(row, pv, nil, nil))
		return nil
	}
	payload := struct {
		ID        string `json:"id"`
		Proj      string `json:"proj,omitempty"`
		Label     string `json:"label,omitempty"`
		Mask      string `json:"mask,omitempty"`
		RevokedBy string `json:"revokedBy"`
		RevokedAt string `json:"revokedAt"`
	}{
		ID: id, Proj: row.Proj, Label: row.Label, Mask: row.Mask,
		RevokedBy: c.Role.String(), RevokedAt: nowStamp(),
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog,
		store.FactMCPTokenRevoked, c.Role.String(), payload); err != nil {
		return err
	}
	// 账本先落，删格尽力而为：鉴权以账本吊销状态为准，删不干净也不会让旧令牌复活。
	client, stateStore := s.Log.Client(), s.Log.StateStore()
	rawPointer, _, err := client.GetState(r.Context(), stateStore, s.mcpPointerKey(id))
	if err == nil && len(rawPointer) > 0 {
		var pointer mcpPointerRecord
		if json.Unmarshal(rawPointer, &pointer) == nil && pointer.Digest != "" {
			_ = client.DeleteState(r.Context(), stateStore, s.Log.Ledger(mcpTokenDigestKeyPrefix+strings.ToLower(pointer.Digest)))
		}
	}
	_ = client.DeleteState(r.Context(), stateStore, s.mcpPointerKey(id))
	_ = client.DeleteState(r.Context(), stateStore, s.mcpPrefKey(id))
	s.publish(integrationsLog, store.FactMCPTokenRevoked, map[string]any{"id": id, "scope": row.EffectiveScope(), "proj": row.Proj})
	row.Revoked = true
	row.RevokedBy = payload.RevokedBy
	row.RevokedAt = payload.RevokedAt
	writeJSON(w, http.StatusOK, mcpTokenRow(row, pv, nil, nil))
	return nil
}