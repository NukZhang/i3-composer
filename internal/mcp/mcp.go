// Package mcp 是锦程侧的 MCP（Model Context Protocol）服务端。
//
// 形态由 Gitee #IL367H 定：锦程部署在服务器，WorkBuddy 跑在客户机。服务器读不到
// 客户机文件系统，也不能要求客户为每台机器开入向端口，所以方向倒过来——
// **WorkBuddy 作为 MCP 客户端，经自定义连接器出站连到锦程**（桌面端用户级配置位于
// `~/.workbuddy/mcp.json`，项目级/插件级为 `.mcp.json`；配置 `type:"http"` 的服务器，
// 字段为 url 与键值对象 headers: {"Authorization": "Bearer ..."}，首次接入需在
// WorkBuddy「连接器 → 自定义连接器 → MCP 服务管理」点击「信任」确认启用）。
//
// 传输只做 streamable HTTP 的最小子集：JSON-RPC 2.0 走 HTTP POST，
// Content-Type 与响应都是 application/json。不做 SSE、不做 Mcp-Session-Id：
//
//   - 本实现的工具都是「读一次 / 写一次」的短请求，没有任何需要服务端主动推送的进度；
//     开一条 SSE 只是多一个长连接与断线重连的状态机，没有对应收益。
//   - 无状态意味着任一请求可以落到任一副本（BFF 本来就可以多副本），
//     不需要为会话在 Redis 里再存一份握手状态。客户端若发 Mcp-Session-Id，忽略即可。
//   - 握手后的「会话」只剩令牌本身，令牌绑定项目，鉴权在 HTTP 层完成（见 internal/bff/mcp.go）。
//
// 本包只依赖一个 Service 接口，不引用 bff 或 store：协议层能单独测，
// 工具语义由调用方实现（锦程里是 bff.mcpBRDService）。
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"
)

// 协议版本。2025-06-18 是当前 streamable HTTP 的正式版；2025-03-26 的
// streamable HTTP 形状与本实现相同（POST + 无状态），一并接受，便于客户端的稍旧实现。
//
// 协商规则：客户端给的版本在支持列表里就回它给的版本；不在列表里（或没给）就回
// 我们支持的最高版本。理由：MCP 的版本协商是「客户端提议、服务端定夺」，
// 服务端回一个自己真能解释的版本比硬回客户端的版本更诚实——回一个不支持的版本号
// 只会让客户端按错误的规则解析响应。
const (
	ProtocolVersion20250618 = "2025-06-18"
	ProtocolVersion20250326 = "2025-03-26"

	// DefaultServerName 是 initialize 回执里的 serverInfo.name。
	DefaultServerName = "ginloop"
	// DefaultServerVersion 与 web/package.json 的产品版本同口径；装配方可以覆盖。
	DefaultServerVersion = "0.3.0"

	// DefaultMaxBody 是单次 JSON-RPC 请求体的上限。BRD/PRD/AT 正文上限 1 MiB，
	// 原型导入上限 5 MiB（Base64 膨胀约 4/3，JSON 转义或 HTML 文本均留足余量）。
	DefaultMaxBody = 8*(1<<20) + (600 << 10)
)

// SupportedProtocolVersions 按「从新到旧」排列。
var SupportedProtocolVersions = []string{ProtocolVersion20250618, ProtocolVersion20250326}

// MCP 方法名。
const (
	MethodInitialize  = "initialize"
	MethodInitialized = "notifications/initialized"
	MethodPing        = "ping"
	MethodToolsList   = "tools/list"
	MethodToolsCall   = "tools/call"
)

// JSON-RPC 2.0 错误码。
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	// -32000 到 -32099 留给实现自定义。鉴权与越权在这里各占一个，
	// 客户端据此区分「令牌要重配」与「令牌没错但不能碰这个项目」。
	CodeUnauthorized = -32001
	CodeForbidden    = -32002

	// CodeToolFailed 只出现在 content 上不是错误对象的地方；工具失败用 isError 表达，
	// 这里保留常量是为了让测试与文档引用同一套编号。
	CodeToolFailed = -32003
)

// 六个工具名。工具是「WorkBuddy 里的 AI 发现项目、读写、获取模板与校验锦程 BRD」的唯一入口。
// 不提供 create_project：项目必须先在锦程工作台创建。
const (
	ToolListProjects     = "list_projects"
	ToolListBRDVersions  = "list_brd_versions"
	ToolGetBRDVersion    = "get_brd_version"
	ToolSubmitBRDDraft   = "submit_brd_draft"
	ToolGetBRDTemplate   = "get_brd_template"
	ToolCheckBRDTemplate = "check_brd_template"
)

// 令牌权限作用域与路由来源常量。
const (
	ScopeAll     = "all"
	ScopeProject = "project"

	RouteExplicit    = "explicit"
	RouteLastProject = "last_project"
	RouteTokenScope  = "token_scope"
)

// 项目路由引导错误码（通过 tools/call 的 isError=true 结构化 JSON 返回，供客户端直接引导用户选择）。
const (
	ErrCodeProjectSelectionRequired = "PROJECT_SELECTION_REQUIRED"
	ErrCodeNoProjectsAvailable      = "NO_PROJECTS_AVAILABLE"
	ErrCodeAmbiguousProject         = "AMBIGUOUS_PROJECT"
	ErrCodeProjectNotFound          = "PROJECT_NOT_FOUND"
	ErrCodeProjectArchived          = "PROJECT_ARCHIVED"
	ErrCodeLastProjectUnavailable   = "LAST_PROJECT_UNAVAILABLE"
)

// maxGuidanceProjects 限制单次错误引导回执中携带的项目候选条数，避免超长上下文。
const maxGuidanceProjects = 50

// VersionSummary 是版本线上一个版本的字数与状态，绝不带正文：
// 「列版本」是选版本用的，把整篇正文塞进列表会让一次读取变成几 MiB。
type VersionSummary struct {
	V           string       `json:"version"`
	St          string       `json:"status"`
	Source      string       `json:"source,omitempty"`
	By          string       `json:"by,omitempty"`
	At          string       `json:"at,omitempty"`
	ConfirmedBy string       `json:"confirmedBy,omitempty"`
	ConfirmedAt string       `json:"confirmedAt,omitempty"`
	Words       int          `json:"words"`
	External    *ExternalRef `json:"external,omitempty"`
}

// VersionText 是某一版的正文与出处。
type VersionText struct {
	V      string `json:"version"`
	St     string `json:"status"`
	Source string `json:"source,omitempty"`
	Words  int    `json:"words"`
	Text   string `json:"text"`
}

// DraftInput 是一次 submit_brd_draft。ExternalID / ExternalVersion 成对出现时
// 参与幂等；Source 是可选的外部标签，缺省由服务层记为 WorkBuddy
// （这一版正文确实由客户机上的 WorkBuddy 写进来）。
type DraftInput struct {
	Project         string
	Text            string
	Note            string
	ExternalID      string
	ExternalVersion string
	Source          string
}

// ExternalRef 是落进账本的出处，回执里原样带回，方便客户端核对。
type ExternalRef struct {
	Source  string `json:"source,omitempty"`
	ID      string `json:"id"`
	Version string `json:"version"`
	ReadAt  string `json:"readAt,omitempty"`
}

// DraftTemplateCounts 是提交草稿后随回执附带的模板解析统计。
type DraftTemplateCounts struct {
	Requirements    int `json:"requirements"`
	Actors          int `json:"actors"`
	ExternalSystems int `json:"externalSystems"`
	PBCBoundaries   int `json:"pbcBoundaries"`
	Scenarios       int `json:"scenarios"`
	BusinessRules   int `json:"businessRules"`
	OpenQuestions   int `json:"openQuestions"`
}

// DraftTemplateSummary 是提交草稿回执里附带的只读模板体检摘要，
// 让 WorkBuddy 无需二次查询即可向用户给出完整业务语言回执。
type DraftTemplateSummary struct {
	Ready              bool                `json:"ready"`
	Complete           bool                `json:"complete"`
	PBCLocked          bool                `json:"pbcLocked"`
	IssueCount         int                 `json:"issueCount"`
	Summary            string              `json:"summary"`
	Counts             DraftTemplateCounts `json:"counts"`
	MissingRequired    []string            `json:"missingRequired,omitempty"`
	MissingRecommended []string            `json:"missingRecommended,omitempty"`
}

// DraftResult 是一次提交的回执。Unchanged=true 表示同一外部版本已经落过，没有新增。
// 无论显式指定还是沿用上次项目，ProjectName 与 Message 均清晰展示本次目标项目名称。
type DraftResult struct {
	Project         string                `json:"project"`
	ProjectID       string                `json:"projectId,omitempty"`
	ProjectName     string                `json:"projectName"`
	RoutedFrom      string                `json:"routedFrom,omitempty"`
	UsedLastProject bool                  `json:"usedLastProject"`
	V               string                `json:"version"`
	Unchanged       bool                  `json:"unchanged"`
	Source          string                `json:"source"`
	External        *ExternalRef          `json:"external,omitempty"`
	TemplateCheck   *DraftTemplateSummary `json:"templateCheck,omitempty"`
	BRDPageURL      string                `json:"brdPageUrl,omitempty"`
	Message         string                `json:"message"`
}

// ProjectSummary 是 list_projects 返回的轻量活跃项目摘要（不含 BRD 正文）。
type ProjectSummary struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	WorkspaceID      string `json:"workspaceId,omitempty"`
	WorkspaceName    string `json:"workspaceName,omitempty"`
	LatestBRDVersion string `json:"latestBrdVersion,omitempty"`
	BRDStatus        string `json:"brdStatus,omitempty"`
	BRDPageURL       string `json:"brdPageUrl,omitempty"`
	IsLastProject    bool   `json:"isLastProject,omitempty"`
}

// ProjectLookup 用于在活跃项目未命中时精准区分「项目已归档」与「项目不存在」。
type ProjectLookup struct {
	Found    bool
	Archived bool
	Project  ProjectSummary
}

// ResolvedProject 是一次工具调用经项目路由解析后的目标项目上下文。
// 未来扩展单元级 PRD / AD / AT 工具时可直接复用此解析结果，再叠加单元定位。
type ResolvedProject struct {
	ID         string
	Name       string
	BRDPageURL string
	RoutedFrom string // RouteExplicit | RouteLastProject | RouteTokenScope
}

// TemplateSection 是标准 BRD 模板中单个章节的规范摘要。
type TemplateSection struct {
	Key      string `json:"key"`
	Heading  string `json:"heading"`
	Title    string `json:"title"`
	Required bool   `json:"required"`
	Level    string `json:"level"`
	Purpose  string `json:"purpose"`
	Example  string `json:"example"`
}

// TemplateDoc 是 get_brd_template / get_artifact_template 的返回载荷：模板版本、默认文件名、正文与章节规范。
type TemplateDoc struct {
	Artifact string            `json:"artifact,omitempty"`
	Version  string            `json:"version"`
	Filename string            `json:"filename"`
	Markdown string            `json:"markdown"`
	Sections []TemplateSection `json:"sections"`
}

// Service 是工具语义的落点。锦程里由 BFF 实现，复用既有项目、单元与 BRD/PRD/AT 读写、模板与校验路径。
//
// 约定：实现返回的 error 文本会原样进 tools/call 的 content（isError=true），
// 所以错误信息必须说清「是什么失败」，不能是「失败」两个字。
type Service interface {
	// 平台项目发现与路由偏好（供 BRD 与 PRD/AT 复用）。
	ListProjects(ctx context.Context, query string) ([]ProjectSummary, error)
	LookupProject(ctx context.Context, idOrName string) (ProjectLookup, error)
	RecordLastProject(ctx context.Context, projectID, projectName string) error

	// BRD 模块。
	ListBRDVersions(ctx context.Context, project string) ([]VersionSummary, error)
	GetBRDVersion(ctx context.Context, project, version string) (VersionText, error)
	SubmitBRDDraft(ctx context.Context, project string, in DraftInput) (DraftResult, error)
	GetBRDTemplate(ctx context.Context, projectName string) (TemplateDoc, error)
	CheckBRDTemplate(ctx context.Context, text, file string) (any, error)

	// 交付单元与 PRD/AT 制品模块（未来扩 AD 直接复用）。
	ListUnits(ctx context.Context, project string) ([]UnitSummary, error)
	LookupUnit(ctx context.Context, project, idCodeOrName string) (UnitLookup, error)
	RecordLastUnit(ctx context.Context, projectID, projectName, unitID, unitName, artifact string, updateProject bool) error
	ListArtifactVersions(ctx context.Context, project, unit, artifact string) ([]ArtifactVersionSummary, string, error)
	GetArtifactVersion(ctx context.Context, project, unit, artifact, version string) (VersionText, error)
	SubmitArtifactDraft(ctx context.Context, project, unit, artifact string, in ArtifactDraftInput) (ArtifactDraftResult, error)
	GetArtifactTemplate(ctx context.Context, artifact, unitName string) (TemplateDoc, error)
	CheckArtifactTemplate(ctx context.Context, artifact, text, file string) (any, error)

	// 交付单元原型发现与导入模块（list_prototypes / submit_prototype）。
	ListPrototypes(ctx context.Context, project, unit string) (PrototypeListResult, error)
	SubmitPrototype(ctx context.Context, project, unit string, in PrototypeSubmitInput) (PrototypeSubmitResult, error)
}

// Scope 是本次请求的令牌权限范围与默认项目/单元路由上下文。
//   - Mode == ScopeAll（或 Mode=="" && Project==""）：平台级全项目令牌，支持通过 project/projectName
//     显式路由或沿用 LastProject（首次无记录时引导用户从已有项目列表选择）。
//   - Mode == ScopeProject（或 Project != ""）：存量/受限单项目令牌，严格锁定单一项目，越权返回 403。
//   - LastUnitsByProject 在两类令牌下均支持按项目记忆上次推送的交付单元。
type Scope struct {
	TokenID                string
	TokenLabel             string
	Mode                   string
	Project                string
	ProjectName            string
	BRDPageURL             string
	AllowedProjects        []string
	OwnerID                string
	LastProject            string
	LastProjectName        string
	LastUnitsByProject     map[string]string
	LastUnitNamesByProject map[string]string
}

// IsProjectScoped 报告当前令牌是否被锁定在单一项目。
func (sc Scope) IsProjectScoped() bool {
	if sc.Mode == ScopeProject {
		return true
	}
	if sc.Mode == ScopeAll {
		return false
	}
	return strings.TrimSpace(sc.Project) != ""
}

// IsAllProjects 报告当前令牌是否为平台级全项目令牌。
func (sc Scope) IsAllProjects() bool {
	return !sc.IsProjectScoped()
}

// allowsProject 校验目标项目 ID 是否在当前令牌权限边界内。
func (sc Scope) allowsProject(projectID string) bool {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return false
	}
	if sc.IsProjectScoped() {
		return sc.Project == projectID
	}
	if len(sc.AllowedProjects) == 0 {
		return true
	}
	for _, allowed := range sc.AllowedProjects {
		if strings.TrimSpace(allowed) == projectID {
			return true
		}
	}
	return false
}

// Server 是协议层。零值不可用，至少要装 Service。
type Server struct {
	Service          Service
	Version          string
	ProtocolVersions []string
	MaxBody          int64
}

func (s *Server) serverVersion() string {
	if s.Version != "" {
		return s.Version
	}
	return DefaultServerVersion
}

func (s *Server) protocolVersions() []string {
	if len(s.ProtocolVersions) > 0 {
		return s.ProtocolVersions
	}
	return SupportedProtocolVersions
}

func (s *Server) maxBody() int64 {
	if s.MaxBody > 0 {
		return s.MaxBody
	}
	return DefaultMaxBody
}

// negotiate 按包注释的规则选版本。
func (s *Server) negotiate(requested string) string {
	requested = strings.TrimSpace(requested)
	for _, v := range s.protocolVersions() {
		if v == requested {
			return v
		}
	}
	return s.protocolVersions()[0]
}

// rpcRequest 是请求体。「是不是通知」只看 id 字段在不在：
// id 缺省或为 null 是通知（无响应体），有值是请求（必回一条）。
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// contentItem 是 tools/call 的返回块。本实现只产出 text。
type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callResult struct {
	Content []contentItem `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// failure 是一次请求级的失败：要么映射成 JSON-RPC 错误（HTTP 200），
// 要么是鉴权/越权（HTTP 401/403）。
type failure struct {
	status  int
	code    int
	message string
}

func (f *failure) Error() string { return f.message }

func rpcFail(code int, format string, args ...any) *failure {
	return &failure{status: http.StatusOK, code: code, message: fmt.Sprintf(format, args...)}
}

// WriteHTTPError 供鉴权层（BFF）写 401/403。错误码按状态码定性：
// 401 → -32001（令牌无效或已吊销），其它 → -32002（令牌没错但不能做这件事）。
func WriteHTTPError(w http.ResponseWriter, status int, message string) {
	code := CodeForbidden
	if status == http.StatusUnauthorized {
		code = CodeUnauthorized
	}
	writeError(w, nil, status, code, message)
}

func writeError(w http.ResponseWriter, id json.RawMessage, status, code int, message string) {
	if id == nil {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

func writeResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func isJSONContentType(ct string) bool {
	media := strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	return media == "application/json"
}

// Handle 处理一次 POST /mcp。鉴权由调用方在进入这里之前完成并给出 Scope。
func (s *Server) Handle(w http.ResponseWriter, r *http.Request, scope Scope) {
	if s == nil || s.Service == nil {
		writeError(w, nil, http.StatusServiceUnavailable, CodeInternalError, "MCP 服务未装配")
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		writeError(w, nil, http.StatusUnsupportedMediaType, CodeInvalidRequest,
			"MCP 只接受 Content-Type: application/json 的 JSON-RPC 请求")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxBody()))
	if err != nil {
		var overflow *http.MaxBytesError
		if errors.As(err, &overflow) {
			writeError(w, nil, http.StatusRequestEntityTooLarge, CodeInvalidRequest,
				fmt.Sprintf("MCP 请求体超过 %d 字节上限", s.maxBody()))
			return
		}
		writeError(w, nil, http.StatusBadRequest, CodeParseError, "读取 MCP 请求体失败："+err.Error())
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeError(w, nil, http.StatusBadRequest, CodeInvalidRequest, "MCP 请求体为空，需要一个 JSON-RPC 2.0 对象")
		return
	}
	// 批量请求不在本单范围：客户端一次发一条，逐条要回执反而更好定位失败的那一条。
	if trimmed[0] == '[' {
		writeError(w, nil, http.StatusBadRequest, CodeInvalidRequest, "不支持 JSON-RPC 批量请求，请一次只发一个请求对象")
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		writeError(w, nil, http.StatusBadRequest, CodeParseError, "JSON-RPC 请求不是合法 JSON："+err.Error())
		return
	}
	if req.JSONRPC != "2.0" {
		writeError(w, req.ID, http.StatusOK, CodeInvalidRequest,
			fmt.Sprintf("jsonrpc 字段必须是 \"2.0\"，实际是 %q", req.JSONRPC))
		return
	}
	notification := len(req.ID) == 0 || string(req.ID) == "null"

	result, fail := s.dispatch(r.Context(), req, scope)
	if notification {
		// 通知没有响应体。会话已初始化、未知通知、工具通知一律 204：
		// 回一个错误对象会被客户端当成「请求得到响应」而报协议错误。
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if fail != nil {
		writeError(w, req.ID, fail.status, fail.code, fail.message)
		return
	}
	writeResult(w, req.ID, result)
}

func (s *Server) dispatch(ctx context.Context, req rpcRequest, scope Scope) (any, *failure) {
	switch req.Method {
	case MethodInitialize:
		return s.initialize(req.Params)
	case MethodPing:
		return map[string]any{}, nil
	case MethodInitialized:
		return map[string]any{}, nil
	case MethodToolsList:
		return map[string]any{"tools": ToolDefinitions()}, nil
	case MethodToolsCall:
		return s.callTool(ctx, req.Params, scope)
	default:
		return nil, rpcFail(CodeMethodNotFound,
			"未知方法 %q；支持 initialize、notifications/initialized、ping、tools/list、tools/call", req.Method)
	}
}

func (s *Server) initialize(params json.RawMessage) (any, *failure) {
	var p struct {
		ProtocolVersion string          `json:"protocolVersion"`
		ClientInfo      json.RawMessage `json:"clientInfo"`
	}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, rpcFail(CodeInvalidParams, "initialize 的 params 应为对象：%v", err)
		}
	}
	return map[string]any{
		"protocolVersion": s.negotiate(p.ProtocolVersion),
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": DefaultServerName, "version": s.serverVersion()},
		"instructions": "Ginloop · 平台级项目 BRD、交付单元 PRD/AT 与原型读写及模板体检（向下兼容存量单项目令牌）。\n" +
			"1. 只往 Ginloop 已有项目与已有交付单元推送，不支持自动新建项目或新建单元；可用 list_projects 查项目、list_units 查项目下交付单元、list_prototypes 查单元已有原型。\n" +
			"2. 支持两级默认路由（Project → Unit）：首次未指定将返回已有项目或单元列表供用户确认，推送成功后自动记住并后续沿用；只读工具不会改变上次目标；存量单项目令牌跨项目返回 403。\n" +
			"3. 每次 submit_brd_draft 完成后必须醒目展示：目标项目名称（projectName）、版本号（version）、是否沿用上次项目（usedLastProject）及确认页链接（brdPageUrl）。\n" +
			"4. 每次 submit_artifact_draft（PRD/AT）完成后必须醒目展示：目标项目名称（projectName）、目标交付单元名称（unitName）、制品类型（PRD/AT）、版本号（version）、是否沿用上次目标（usedLastProject/usedLastUnit）、当前文档方案页直达链接（artifactPageUrl）以及「下一步前往生成/查看 PBC 详细 AD」直达链接（detailAdPageUrl）。\n" +
			"5. 每次 submit_prototype 完成后必须醒目展示：目标项目名称（projectName）、目标交付单元名称（unitName）、文件名（fileName）、交付状态/版本号（delivered/version）、原型查看直达链接（protoPageUrl）以及「下一步前往生成/查看 PBC 详细 AD」直达链接（detailAdPageUrl）。HTML 原型默认 deliver=true，落交付草稿与原件后立即支持原型页渲染与 PBC 详细 AD 原型语义提取。\n" +
			"6. 所有提交工具只落草稿/原型原件（不自动确认/接受/提交）；推荐先用 get_*_template 与 check_*_template 做只读体检后再推送。",
	}, nil
}

func decodeArgs(raw json.RawMessage, out any) *failure {
	if len(raw) == 0 || string(raw) == "null" {
		// 参数对象可缺省，按空对象处理：必填项由各工具的显式校验点名。
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return rpcFail(CodeInvalidParams, "tools/call 的 arguments 与工具入参不符：%v", err)
	}
	return nil
}

// normalizeProjectLabel 归一化项目名称：去掉外层书名号/引号、折叠全角标点与空格、ASCII 小写。
func normalizeProjectLabel(raw string) string {
	s := strings.TrimSpace(raw)
	for {
		trimmed := s
		for _, pair := range [][2]string{
			{"《", "》"}, {"「", "」"}, {"『", "』"},
			{"\"", "\""}, {"'", "'"}, {"“", "”"}, {"‘", "’"},
		} {
			if strings.HasPrefix(trimmed, pair[0]) && strings.HasSuffix(trimmed, pair[1]) && len(trimmed) > len(pair[0])+len(pair[1]) {
				trimmed = strings.TrimSpace(trimmed[len(pair[0]) : len(trimmed)-len(pair[1])])
			}
		}
		if trimmed == s {
			break
		}
		s = trimmed
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\u3000', '\t', '\n', '\r':
			b.WriteByte(' ')
		case '（':
			b.WriteByte('(')
		case '）':
			b.WriteByte(')')
		case '－', '—', '–', '−':
			b.WriteByte('-')
		case '：':
			b.WriteByte(':')
		case '·':
			b.WriteByte(' ')
		default:
			// 全角 ASCII 转半角，降低中英文输入法切换带来的假不匹配。
			if r >= 0xFF01 && r <= 0xFF5E {
				r = r - 0xFEE0
			}
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return strings.TrimSpace(b.String())
}

// compactProjectLabel 移除空白和常见分隔符，便于做忽略标点与空格的一致性比对。
func compactProjectLabel(norm string) string {
	var b strings.Builder
	b.Grow(len(norm))
	for _, r := range norm {
		if unicode.IsSpace(r) || strings.ContainsRune("()-_:/,，、.", r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// looksLikeProjectID 精确识别项目内部 ID 形态：
//   - ^p[0-9a-f]{4,}$：覆盖 newID("p") 产出的全部十六进制 ID（包含约 1.98% 全字母 hex 如 pface/pfeed/pcafe）；
//   - ^p[0-9]+$：兼容 p1 / p2 / p9999 等数字 ID；
//   - ^p[-_][a-z0-9_-]+$：兼容 p-mcp-a / p-zero-id 等显式前缀 ID。
//
// 英文单词前缀（如 portal-2026）不命中上述规则，避免误伤正常英文项目简称；
// 命中者只允许按真实项目 ID 精确匹配，绝不走名称简称匹配。
func looksLikeProjectID(norm string) bool {
	if len(norm) < 2 || norm[0] != 'p' {
		return false
	}
	rest := norm[1:]
	// 规则 1：纯数字 ID（如 p1、p9999）。
	allDigits := true
	for _, r := range rest {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return true
	}
	// 规则 2：p + ≥4 位十六进制（覆盖 newID("p") 含全字母 hex ID 如 pface/pfeed/pcafe）。
	if len(rest) >= 4 {
		allHex := true
		for _, r := range rest {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				allHex = false
				break
			}
		}
		if allHex {
			return true
		}
	}
	// 规则 3：p- / p_ 显式前缀 ID（如 p-mcp-b、p-zero-id）。
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '_') {
		for _, r := range rest[1:] {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
				return false
			}
		}
		return true
	}
	return false
}

// splitProjectTokens 按空白、标点以及「ASCII 字母数字 ↔ 非 ASCII 文字」边界切分语义词段。
// 不切分连续英文词（deepface/ginspace/portal 保持完整）也不切分连续中文词组（园区版/智慧园区管理平台保持完整），
// 杜绝跨词边界子串（如 space锦域园、pface 从 deepface 切出）误匹配。
func splitProjectTokens(norm string) []string {
	var out []string
	var cur []rune
	curClass := 0 // 0=none, 1=ascii-alnum, 2=other(cjk/unicode letter)
	flush := func() {
		if len(cur) > 0 {
			out = append(out, string(cur))
			cur = cur[:0]
			curClass = 0
		}
	}
	for _, r := range norm {
		if unicode.IsSpace(r) || strings.ContainsRune("()-_:/,，、.|", r) {
			flush()
			continue
		}
		cls := 2
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cls = 1
		}
		if curClass != 0 && cls != curClass {
			flush()
		}
		cur = append(cur, r)
		curClass = cls
	}
	flush()
	return out
}

// stripParenthetical 去掉名称中的括号别名片段（例如把 ginspace(锦域)园区版 变为 ginspace 园区版）。
func stripParenthetical(norm string) string {
	var b strings.Builder
	b.Grow(len(norm))
	depth := 0
	for _, r := range norm {
		switch r {
		case '(':
			if depth == 0 {
				b.WriteByte(' ')
			}
			depth++
		case ')':
			if depth > 0 {
				depth--
				if depth == 0 {
					b.WriteByte(' ')
				}
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// beforeLastDash 返回最后一个连字符之前的主干（用于剥离如 -WorkBuddy接入 这类尾部接入后缀）。
func beforeLastDash(norm string) string {
	idx := strings.LastIndexByte(norm, '-')
	if idx <= 0 {
		return ""
	}
	return strings.TrimSpace(norm[:idx])
}

func tokensRuneLen(tokens []string) int {
	n := 0
	for _, t := range tokens {
		n += len([]rune(t))
	}
	return n
}

func tokensEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func tokensHasPrefix(full, prefix []string) bool {
	if len(prefix) == 0 || len(prefix) > len(full) {
		return false
	}
	for i := range prefix {
		if full[i] != prefix[i] {
			return false
		}
	}
	return true
}

func hasDuplicateTokens(tokens []string) bool {
	seen := make(map[string]struct{}, len(tokens))
	for _, t := range tokens {
		if _, dup := seen[t]; dup {
			return true
		}
		seen[t] = struct{}{}
	}
	return false
}

// ProjectNameMatches 暴露与协议层完全一致的防误推项目名称匹配规则，供 BFF 归档项目探测复用。
func ProjectNameMatches(input, actual string) bool {
	return projectNameMatches(input, actual)
}

// projectNameMatches 判断调用方提供的页面可见项目名称是否指向令牌绑定的真实项目。
//
// 严格防误推口径（杜绝共享品牌前缀、公共后缀、重复词凑长度、倒序与跨词边界子串绕过）：
//  1. 命中项目 ID 形态（looksLikeProjectID）的输入绝不走名称匹配；
//  2. 归一化去空白与标点后与真实项目名完全一致 → 匹配；
//  3. 结构化简称匹配（须 ≥2 个不重复语义词段、唯一覆盖 ≥5 字符，且从首段有序边界对齐）：
//     - 精确匹配「去括号别名」或「去尾部 -后缀」后的主干（如「GinSpace（锦域）园区版」「GinSpace 园区版」）；
//     - 或构成完整名 / 去括号名的连续词段前缀且唯一覆盖长度严格超过目标的 50%（如「Portal-2026」匹配「Portal-2026 园区版」）；
//  4. 其余一律判为不匹配，宁可 403 拦截提醒也不误推到同系列或错误项目。
func projectNameMatches(input, actual string) bool {
	normIn := normalizeProjectLabel(input)
	normAct := normalizeProjectLabel(actual)
	if normIn == "" || normAct == "" {
		return false
	}
	if looksLikeProjectID(normIn) {
		return false
	}
	compactIn := compactProjectLabel(normIn)
	compactAct := compactProjectLabel(normAct)
	if compactIn == "" || compactAct == "" {
		return false
	}
	if compactIn == compactAct {
		return true
	}

	inTokens := splitProjectTokens(normIn)
	if len(inTokens) < 2 || tokensRuneLen(inTokens) < 5 || hasDuplicateTokens(inTokens) {
		return false
	}

	fullTokens := splitProjectTokens(normAct)
	noParenNorm := stripParenthetical(normAct)
	noParenTokens := splitProjectTokens(noParenNorm)

	// 规则 3a：精确命中去括号 / 去尾部接入后缀（如 -WorkBuddy接入）的核心主干。
	coreStems := [][]string{noParenTokens}
	if stem := beforeLastDash(normAct); stem != "" {
		coreStems = append(coreStems, splitProjectTokens(stem))
	}
	if stem := beforeLastDash(noParenNorm); stem != "" {
		coreStems = append(coreStems, splitProjectTokens(stem))
	}
	for _, stemTokens := range coreStems {
		if len(stemTokens) >= 2 && tokensEqual(inTokens, stemTokens) {
			return true
		}
	}

	// 规则 3b：连续词段前缀匹配（如 Portal-2026 匹配 Portal-2026 园区版），
	// 必须从首段起步、边界对齐、互不重叠且唯一覆盖长度严格超过 50%。
	inRuneLen := tokensRuneLen(inTokens)
	for _, candTokens := range [][]string{fullTokens, noParenTokens} {
		if len(candTokens) >= 2 && tokensHasPrefix(candTokens, inTokens) && inRuneLen*2 > tokensRuneLen(candTokens) {
			return true
		}
	}
	return false
}

func projectMismatchFailure(scope Scope, given string) *failure {
	if scope.ProjectName != "" {
		return &failure{
			status: http.StatusForbidden,
			code:   CodeForbidden,
			message: fmt.Sprintf("当前连接器绑定的是项目「%s」（%s），与指定的「%s」不一致，已拦截操作以防误推。请确认目标项目名称，或在 Ginloop 为目标项目重新生成连接器令牌。",
				scope.ProjectName, scope.Project, given),
		}
	}
	return &failure{
		status:  http.StatusForbidden,
		code:    CodeForbidden,
		message: fmt.Sprintf("令牌绑定项目 %s，不能访问项目 %s", scope.Project, given),
	}
}

func projectForbiddenFailure(projectID, projectName string) *failure {
	if projectName != "" {
		return &failure{
			status:  http.StatusForbidden,
			code:    CodeForbidden,
			message: fmt.Sprintf("当前令牌无权访问项目「%s」（%s），已拦截操作以防越权", projectName, projectID),
		}
	}
	return &failure{
		status:  http.StatusForbidden,
		code:    CodeForbidden,
		message: fmt.Sprintf("当前令牌无权访问项目 %s", projectID),
	}
}

// filterVisibleProjects 按令牌作用域裁剪可见项目列表，标记并置顶上次推送项目。
func filterVisibleProjects(raw []ProjectSummary, scope Scope) []ProjectSummary {
	out := make([]ProjectSummary, 0, len(raw))
	for _, p := range raw {
		if !scope.allowsProject(p.ID) {
			continue
		}
		if scope.IsAllProjects() && scope.LastProject != "" && p.ID == scope.LastProject {
			p.IsLastProject = true
		} else {
			p.IsLastProject = false
		}
		out = append(out, p)
	}
	// 上次推送项目置顶，便于 AI 与用户一眼识别当前默认目标；其余保持服务层给定顺序。
	if scope.IsAllProjects() && scope.LastProject != "" {
		for i := 1; i < len(out); i++ {
			if out[i].IsLastProject {
				top := out[i]
				copy(out[1:i+1], out[0:i])
				out[0] = top
				break
			}
		}
	}
	return out
}

func filterProjectsByQuery(projects []ProjectSummary, query string) []ProjectSummary {
	q := normalizeProjectLabel(query)
	if q == "" {
		return projects
	}
	compactQ := compactProjectLabel(q)
	out := make([]ProjectSummary, 0, len(projects))
	for _, p := range projects {
		fields := []string{p.Name, p.ID, p.WorkspaceName}
		matched := false
		for _, f := range fields {
			nf := normalizeProjectLabel(f)
			if nf == "" {
				continue
			}
			if strings.Contains(nf, q) || (compactQ != "" && strings.Contains(compactProjectLabel(nf), compactQ)) {
				matched = true
				break
			}
		}
		if matched {
			out = append(out, p)
		}
	}
	return out
}

// matchProjectInList 按三档确定性规则在活跃项目列表里定位目标项目：
//  1. 精确 ID 匹配（若输入命中 looksLikeProjectID，则严禁退化为名称模糊匹配）；
//  2. 归一化去标点后的精确项目名匹配；
//  3. 结构化名称/简称匹配（复用 projectNameMatches 防误推口径）。
func matchProjectInList(input string, projects []ProjectSummary) []ProjectSummary {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil
	}
	for _, p := range projects {
		if p.ID == input {
			return []ProjectSummary{p}
		}
	}
	normIn := normalizeProjectLabel(input)
	if normIn == "" || looksLikeProjectID(normIn) {
		return nil
	}
	compactIn := compactProjectLabel(normIn)
	if compactIn != "" {
		var exact []ProjectSummary
		for _, p := range projects {
			if compactProjectLabel(normalizeProjectLabel(p.Name)) == compactIn {
				exact = append(exact, p)
			}
		}
		if len(exact) > 0 {
			return exact
		}
	}
	var fuzzy []ProjectSummary
	for _, p := range projects {
		if projectNameMatches(input, p.Name) {
			fuzzy = append(fuzzy, p)
		}
	}
	return fuzzy
}

func intersectProjects(a, b []ProjectSummary) []ProjectSummary {
	set := make(map[string]struct{}, len(b))
	for _, p := range b {
		set[p.ID] = struct{}{}
	}
	var out []ProjectSummary
	for _, p := range a {
		if _, ok := set[p.ID]; ok {
			out = append(out, p)
		}
	}
	return out
}

func projectGuidanceError(code, message string, projects []ProjectSummary) *callResult {
	type guidanceItem struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		WorkspaceName    string `json:"workspaceName,omitempty"`
		LatestBRDVersion string `json:"latestBrdVersion,omitempty"`
		IsLastProject    bool   `json:"isLastProject,omitempty"`
	}
	total := len(projects)
	truncated := false
	shown := projects
	if len(shown) > maxGuidanceProjects {
		shown = shown[:maxGuidanceProjects]
		truncated = true
	}
	items := make([]guidanceItem, 0, len(shown))
	for _, p := range shown {
		items = append(items, guidanceItem{
			ID:               p.ID,
			Name:             p.Name,
			WorkspaceName:    p.WorkspaceName,
			LatestBRDVersion: p.LatestBRDVersion,
			IsLastProject:    p.IsLastProject,
		})
	}
	payload := struct {
		Code      string         `json:"code"`
		Message   string         `json:"message"`
		Total     int            `json:"total"`
		Truncated bool           `json:"truncated,omitempty"`
		Projects  []guidanceItem `json:"projects"`
	}{
		Code:      code,
		Message:   message,
		Total:     total,
		Truncated: truncated,
		Projects:  items,
	}
	body, err := marshalMCPJSON(payload)
	if err != nil {
		res := textResult(message, true)
		return &res
	}
	res := textResult(body, true)
	return &res
}

// resolveProject 统一收口平台级全项目令牌与存量单项目令牌的目标项目解析（15 场景决策表）。
// 返回三元组：解析成功目标 / 工具级结构化引导错误（isError=true）/ 协议或权限级错误（403 或 -32602）。
func (s *Server) resolveProject(ctx context.Context, argProject, argProjectName string, scope Scope) (ResolvedProject, *callResult, *failure) {
	argProject = strings.TrimSpace(argProject)
	argProjectName = strings.TrimSpace(argProjectName)

	// 分支 A：存量/受限单项目令牌（保持 100% 既有防误推 403 语义）。
	if scope.IsProjectScoped() {
		matchesBound := func(candidate string) bool {
			if candidate == scope.Project {
				return true
			}
			return scope.ProjectName != "" && projectNameMatches(candidate, scope.ProjectName)
		}
		if argProject != "" && !matchesBound(argProject) {
			return ResolvedProject{}, nil, projectMismatchFailure(scope, argProject)
		}
		if argProjectName != "" && !matchesBound(argProjectName) {
			return ResolvedProject{}, nil, projectMismatchFailure(scope, argProjectName)
		}
		return ResolvedProject{
			ID:         scope.Project,
			Name:       scope.ProjectName,
			BRDPageURL: scope.BRDPageURL,
			RoutedFrom: RouteTokenScope,
		}, nil, nil
	}

	// 分支 B：平台级全项目令牌。
	rawProjects, err := s.Service.ListProjects(ctx, "")
	if err != nil {
		res := toolError(err)
		return ResolvedProject{}, &res, nil
	}
	visible := filterVisibleProjects(rawProjects, scope)

	// B1：调用方未指定项目 → 查上次推送项目（A 方案）或首次引导选择。
	if argProject == "" && argProjectName == "" {
		lastID := strings.TrimSpace(scope.LastProject)
		if lastID == "" {
			if len(visible) == 0 {
				return ResolvedProject{}, projectGuidanceError(
					ErrCodeNoProjectsAvailable,
					"Ginloop 当前还没有任何活跃项目。MCP 不支持自动新建项目，请先在 Ginloop 工作台创建项目后再推送。",
					nil,
				), nil
			}
			return ResolvedProject{}, projectGuidanceError(
				ErrCodeProjectSelectionRequired,
				"首次推送请先指定目标项目（推送成功后将自动记住该项目，后续未指定项目时默认沿用）。MCP 不支持自动新建项目，请先从以下 Ginloop 已有项目中选择：",
				visible,
			), nil
		}
		for _, p := range visible {
			if p.ID == lastID {
				return ResolvedProject{
					ID:         p.ID,
					Name:       p.Name,
					BRDPageURL: p.BRDPageURL,
					RoutedFrom: RouteLastProject,
				}, nil, nil
			}
		}
		// 上次推送项目已归档或不存在：绝不盲推到其他项目，提示用户重新选择。
		lastLabel := strings.TrimSpace(scope.LastProjectName)
		if lookup, lerr := s.Service.LookupProject(ctx, lastID); lerr == nil && lookup.Found && strings.TrimSpace(lookup.Project.Name) != "" {
			lastLabel = strings.TrimSpace(lookup.Project.Name)
		}
		if lastLabel == "" {
			lastLabel = lastID
		}
		msg := fmt.Sprintf("上次推送的项目「%s」已归档或不存在，无法继续沿用。MCP 不支持自动新建项目，请从以下 Ginloop 已有项目中重新选择目标项目：", lastLabel)
		if len(visible) == 0 {
			msg = fmt.Sprintf("上次推送的项目「%s」已归档或不存在，且 Ginloop 当前没有其他活跃项目。MCP 不支持自动新建项目，请先在 Ginloop 恢复或创建项目后再推送。", lastLabel)
		}
		return ResolvedProject{}, projectGuidanceError(ErrCodeLastProjectUnavailable, msg, visible), nil
	}

	// B2：显式指定了 project 和/或 projectName。
	var matched []ProjectSummary
	queryLabel := argProject
	if argProject != "" && argProjectName != "" {
		m1 := matchProjectInList(argProject, rawProjects)
		m2 := matchProjectInList(argProjectName, rawProjects)
		if len(m1) > 0 && len(m2) > 0 {
			inter := intersectProjects(m1, m2)
			if len(inter) == 0 {
				return ResolvedProject{}, nil, rpcFail(CodeInvalidParams,
					"project（%s）与 projectName（%s）指向不同项目，请只传一个或保持一致", argProject, argProjectName)
			}
			matched = inter
		} else if len(m1) > 0 || len(m2) > 0 {
			return ResolvedProject{}, nil, rpcFail(CodeInvalidParams,
				"project（%s）与 projectName（%s）不一致，请只传一个或保持一致", argProject, argProjectName)
		} else {
			if argProject != argProjectName && normalizeProjectLabel(argProject) != normalizeProjectLabel(argProjectName) {
				return ResolvedProject{}, nil, rpcFail(CodeInvalidParams,
					"project（%s）与 projectName（%s）不一致，请只传一个或保持一致", argProject, argProjectName)
			}
			matched = nil
		}
	} else {
		if queryLabel == "" {
			queryLabel = argProjectName
		}
		matched = matchProjectInList(queryLabel, rawProjects)
	}

	if len(matched) == 1 {
		target := matched[0]
		if !scope.allowsProject(target.ID) {
			return ResolvedProject{}, nil, projectForbiddenFailure(target.ID, target.Name)
		}
		return ResolvedProject{
			ID:         target.ID,
			Name:       target.Name,
			BRDPageURL: target.BRDPageURL,
			RoutedFrom: RouteExplicit,
		}, nil, nil
	}
	if len(matched) > 1 {
		// 仅保留令牌可见候选，避免透出白名单外项目。
		allowedMatched := filterVisibleProjects(matched, scope)
		if len(allowedMatched) == 1 {
			target := allowedMatched[0]
			return ResolvedProject{
				ID:         target.ID,
				Name:       target.Name,
				BRDPageURL: target.BRDPageURL,
				RoutedFrom: RouteExplicit,
			}, nil, nil
		}
		if len(allowedMatched) == 0 {
			return ResolvedProject{}, nil, projectForbiddenFailure(queryLabel, "")
		}
		return ResolvedProject{}, projectGuidanceError(
			ErrCodeAmbiguousProject,
			fmt.Sprintf("「%s」同时匹配到 %d 个已有项目，为防误推已停止操作，请向用户确认具体目标项目后再重试：", queryLabel, len(allowedMatched)),
			allowedMatched,
		), nil
	}

	// 0 命中活跃项目：检查是否命中已归档项目以给精准提示，否则提示不存在且不自动新建。
	if lookup, lerr := s.Service.LookupProject(ctx, queryLabel); lerr == nil && lookup.Found && lookup.Archived {
		if !scope.allowsProject(lookup.Project.ID) {
			return ResolvedProject{}, nil, projectForbiddenFailure(lookup.Project.ID, lookup.Project.Name)
		}
		name := strings.TrimSpace(lookup.Project.Name)
		if name == "" {
			name = lookup.Project.ID
		}
		return ResolvedProject{}, projectGuidanceError(
			ErrCodeProjectArchived,
			fmt.Sprintf("项目「%s」（%s）已归档，无法经 MCP 操作；请先在 Ginloop 恢复该项目，或从以下活跃项目中选择：", name, lookup.Project.ID),
			visible,
		), nil
	}
	return ResolvedProject{}, projectGuidanceError(
		ErrCodeProjectNotFound,
		fmt.Sprintf("未找到匹配「%s」的已有项目。MCP 不支持自动新建项目，请先在 Ginloop 工作台创建该项目，或从以下已有项目中选择：", queryLabel),
		visible,
	), nil
}

func formatDraftMessage(r DraftResult) string {
	name := strings.TrimSpace(r.ProjectName)
	if name == "" {
		name = r.Project
	}
	if r.Unchanged {
		extID, extVer := "", ""
		if r.External != nil {
			extID, extVer = r.External.ID, r.External.Version
		}
		if r.UsedLastProject {
			return fmt.Sprintf("已是最新（自动沿用上次推送的项目「%s」）：外部文档 %s 版本 %s 已落为 %s，本次未新增",
				name, extID, extVer, r.V)
		}
		return fmt.Sprintf("已是最新：项目「%s」的外部文档 %s 版本 %s 已落为 %s，本次未新增",
			name, extID, extVer, r.V)
	}
	switch r.RoutedFrom {
	case RouteLastProject:
		return fmt.Sprintf("已自动沿用上次推送的项目「%s」：新增 BRD 草稿 %s（未确认；确认请在 Ginloop 页面完成）。如需推送到其他项目，下次请指定项目名称。",
			name, r.V)
	case RouteExplicit:
		return fmt.Sprintf("已推送到项目「%s」：新增 BRD 草稿 %s（未确认；确认请在 Ginloop 页面完成）",
			name, r.V)
	default:
		return fmt.Sprintf("已为项目「%s」新增草稿 %s（未确认；确认请在 Ginloop 页面完成）",
			name, r.V)
	}
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage, scope Scope) (any, *failure) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(params) == 0 || string(params) == "null" {
		return nil, rpcFail(CodeInvalidParams, "tools/call 需要 name 与 arguments")
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, rpcFail(CodeInvalidParams, "tools/call 的 params 应为对象：%v", err)
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return nil, rpcFail(CodeInvalidParams, "tools/call 缺少 name")
	}

	switch p.Name {
	case ToolListProjects:
		var args struct {
			Query string `json:"query"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		rawProjects, err := s.Service.ListProjects(ctx, "")
		if err != nil {
			return toolError(err), nil
		}
		visible := filterVisibleProjects(rawProjects, scope)
		filtered := filterProjectsByQuery(visible, args.Query)
		lastValid := false
		lastName := strings.TrimSpace(scope.LastProjectName)
		if scope.IsAllProjects() && scope.LastProject != "" {
			for _, p := range visible {
				if p.ID == scope.LastProject {
					lastValid = true
					if strings.TrimSpace(p.Name) != "" {
						lastName = strings.TrimSpace(p.Name)
					}
					break
				}
			}
		}
		tokenScope := ScopeAll
		boundProject := ""
		if scope.IsProjectScoped() {
			tokenScope = ScopeProject
			boundProject = scope.Project
		}
		payload := struct {
			TokenScope       string           `json:"tokenScope"`
			BoundProject     string           `json:"boundProject,omitempty"`
			LastProject      string           `json:"lastProject,omitempty"`
			LastProjectName  string           `json:"lastProjectName,omitempty"`
			LastProjectValid *bool            `json:"lastProjectValid,omitempty"`
			Total            int              `json:"total"`
			Matched          int              `json:"matched"`
			Projects         []ProjectSummary `json:"projects"`
			Note             string           `json:"note"`
		}{
			TokenScope:   tokenScope,
			BoundProject: boundProject,
			Total:        len(visible),
			Matched:      len(filtered),
			Projects:     filtered,
			Note:         "仅列出 Ginloop 已有活跃项目；MCP 不支持自动新建项目，如需新建请先在 Ginloop 工作台创建。",
		}
		if scope.IsAllProjects() && scope.LastProject != "" {
			payload.LastProject = scope.LastProject
			payload.LastProjectName = lastName
			v := lastValid
			payload.LastProjectValid = &v
		}
		body, err := marshalMCPJSON(payload)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化项目列表失败：%v", err)
		}
		return textResult(body, false), nil

	case ToolListBRDVersions:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		resolved, guidance, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail
		}
		if guidance != nil {
			return *guidance, nil
		}
		versions, err := s.Service.ListBRDVersions(ctx, resolved.ID)
		if err != nil {
			return toolError(err), nil
		}
		view, err := storeListPayload(resolved, versions)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化 BRD 版本摘要失败：%v", err)
		}
		return textResult(view, false), nil

	case ToolGetBRDVersion:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
			Version     string `json:"version"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		version := strings.TrimSpace(args.Version)
		if scope.IsProjectScoped() {
			resolved, guidance, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope)
			if fail != nil {
				return nil, fail
			}
			if guidance != nil {
				return *guidance, nil
			}
			if version == "" {
				return nil, rpcFail(CodeInvalidParams, "get_brd_version 缺少 version（如 v0.1）")
			}
			doc, err := s.Service.GetBRDVersion(ctx, resolved.ID, version)
			if err != nil {
				return toolError(err), nil
			}
			return textResult(doc.Text, false), nil
		}
		if version == "" {
			return nil, rpcFail(CodeInvalidParams, "get_brd_version 缺少 version（如 v0.1）")
		}
		resolved, guidance, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail
		}
		if guidance != nil {
			return *guidance, nil
		}
		doc, err := s.Service.GetBRDVersion(ctx, resolved.ID, version)
		if err != nil {
			return toolError(err), nil
		}
		return textResult(doc.Text, false), nil

	case ToolSubmitBRDDraft:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
			// Text 用指针区分「没给这个字段」（-32602，参数不全）
			// 与「给了空正文」（交给服务层的 validateBRDText 判「不能为空」）——
			// 后者是内容问题，错误信息应和页面保存时一致。
			Text            *string `json:"text"`
			Note            string  `json:"note"`
			ExternalID      string  `json:"externalId"`
			ExternalVersion string  `json:"externalVersion"`
			Source          string  `json:"source"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		externalID := strings.TrimSpace(args.ExternalID)
		externalVersion := strings.TrimSpace(args.ExternalVersion)
		var resolved ResolvedProject
		if scope.IsProjectScoped() {
			var guidance *callResult
			var fail *failure
			resolved, guidance, fail = s.resolveProject(ctx, args.Project, args.ProjectName, scope)
			if fail != nil {
				return nil, fail
			}
			if guidance != nil {
				return *guidance, nil
			}
		}
		if args.Text == nil {
			return nil, rpcFail(CodeInvalidParams, "submit_brd_draft 缺少 text（BRD 正文 Markdown）")
		}
		if (externalID == "") != (externalVersion == "") {
			return nil, rpcFail(CodeInvalidParams, "externalId 与 externalVersion 需要同时提供，否则无法判幂等")
		}
		if scope.IsAllProjects() {
			var guidance *callResult
			var fail *failure
			resolved, guidance, fail = s.resolveProject(ctx, args.Project, args.ProjectName, scope)
			if fail != nil {
				return nil, fail
			}
			if guidance != nil {
				return *guidance, nil
			}
		}
		result, err := s.Service.SubmitBRDDraft(ctx, resolved.ID, DraftInput{
			Project: resolved.ID, Text: *args.Text, Note: args.Note,
			ExternalID: externalID, ExternalVersion: externalVersion, Source: strings.TrimSpace(args.Source),
		})
		if err != nil {
			return toolError(err), nil
		}
		result.Project = resolved.ID
		result.ProjectID = resolved.ID
		if strings.TrimSpace(result.ProjectName) == "" {
			result.ProjectName = strings.TrimSpace(resolved.Name)
		}
		if result.ProjectName == "" {
			result.ProjectName = resolved.ID
		}
		if result.BRDPageURL == "" && resolved.BRDPageURL != "" {
			result.BRDPageURL = resolved.BRDPageURL
		}
		result.RoutedFrom = resolved.RoutedFrom
		result.UsedLastProject = resolved.RoutedFrom == RouteLastProject
		result.Message = formatDraftMessage(result)

		// 仅全项目令牌在 submit_brd_draft 成功后更新上次推送项目偏好（尽力而为，不反悔已落账草稿）。
		if scope.IsAllProjects() {
			_ = s.Service.RecordLastProject(ctx, resolved.ID, result.ProjectName)
		}

		body, err := marshalMCPJSON(result)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化提交回执失败：%v", err)
		}
		return textResult(body, false), nil

	case ToolGetBRDTemplate:
		var args struct {
			ProjectName string `json:"projectName"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		doc, err := s.Service.GetBRDTemplate(ctx, strings.TrimSpace(args.ProjectName))
		if err != nil {
			return toolError(err), nil
		}
		body, err := marshalMCPJSON(doc)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化 BRD 标准模板失败：%v", err)
		}
		return textResult(body, false), nil

	case ToolCheckBRDTemplate:
		var args struct {
			Text *string `json:"text"`
			File string  `json:"file"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		if args.Text == nil {
			return nil, rpcFail(CodeInvalidParams, "check_brd_template 缺少 text（待校验的 BRD 正文 Markdown）")
		}
		report, err := s.Service.CheckBRDTemplate(ctx, *args.Text, strings.TrimSpace(args.File))
		if err != nil {
			return toolError(err), nil
		}
		body, err := marshalMCPJSON(report)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化 BRD 模板检查报告失败：%v", err)
		}
		return textResult(body, false), nil

	default:
		if res, fail, handled := s.callUnitArtifactTool(ctx, p.Name, p.Arguments, scope); handled {
			return res, fail
		}
		if res, fail, handled := s.callPrototypeTool(ctx, p.Name, p.Arguments, scope); handled {
			return res, fail
		}
		// MCP 规定未知工具名按「参数不合法」处理（-32602），不是「方法不存在」。
		return nil, rpcFail(CodeInvalidParams, "未知工具 %q；可用工具：%s、%s、%s、%s、%s、%s、%s、%s、%s、%s、%s、%s、%s、%s",
			p.Name, ToolListProjects, ToolListBRDVersions, ToolGetBRDVersion, ToolSubmitBRDDraft, ToolGetBRDTemplate, ToolCheckBRDTemplate,
			ToolListUnits, ToolListArtifactVersions, ToolGetArtifactVersion, ToolSubmitArtifactDraft, ToolGetArtifactTemplate, ToolCheckArtifactTemplate,
			ToolListPrototypes, ToolSubmitPrototype)
	}
}

func textResult(text string, isError bool) callResult {
	return callResult{Content: []contentItem{{Type: "text", Text: text}}, IsError: isError}
}

// toolError 把服务层的失败翻成工具结果：isError=true + 原因原文。
// 用 result 而不是 JSON-RPC error，客户端才能把这句话原样展示给用户
// （版本不存在、正文超限这类是「工具做不了」，不是「请求不合协议」）。
func toolError(err error) callResult {
	return textResult(err.Error(), true)
}

// marshalMCPJSON 序列化工具回执并关闭 HTML 转义，避免 brdPageUrl 中的 & 与模板中的 <> 被转成 \u0026。
func marshalMCPJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func storeListPayload(resolved ResolvedProject, versions []VersionSummary) (string, error) {
	if versions == nil {
		versions = []VersionSummary{}
	}
	payload := struct {
		Project               string           `json:"project"`
		ProjectID             string           `json:"projectId"`
		ProjectName           string           `json:"projectName,omitempty"`
		RoutedFrom            string           `json:"routedFrom,omitempty"`
		UsedLastProject       bool             `json:"usedLastProject,omitempty"`
		Versions              []VersionSummary `json:"versions"`
		Current               string           `json:"current,omitempty"`
		LatestVersion         string           `json:"latestVersion,omitempty"`
		LatestExternalID      string           `json:"latestExternalId,omitempty"`
		LatestExternalVersion string           `json:"latestExternalVersion,omitempty"`
		BRDPageURL            string           `json:"brdPageUrl,omitempty"`
	}{
		Project:         resolved.ID,
		ProjectID:       resolved.ID,
		ProjectName:     resolved.Name,
		RoutedFrom:      resolved.RoutedFrom,
		UsedLastProject: resolved.RoutedFrom == RouteLastProject,
		Versions:        versions,
		BRDPageURL:      resolved.BRDPageURL,
	}
	if len(versions) > 0 {
		latest := versions[len(versions)-1]
		payload.Current = latest.V
		payload.LatestVersion = latest.V
	}
	// 仅选取 MCP 通道落账的最近外部出处（source=="mcp" 或老单测缺省 source），
	// 避免飞书等其它连接器（如 cx01）的外部版本号误导 WorkBuddy 自动递增。
	for i := len(versions) - 1; i >= 0; i-- {
		if ext := versions[i].External; ext != nil && ext.ID != "" && (ext.Source == "" || ext.Source == "mcp") {
			payload.LatestExternalID = ext.ID
			payload.LatestExternalVersion = ext.Version
			break
		}
	}
	return marshalMCPJSON(payload)
}

// ToolDefinitions 是十四张工具名片的唯一来源：协议层 tools/list、文档与测试都读它。
func ToolDefinitions() []map[string]any {
	project := map[string]any{
		"type": "string",
		"description": "可选：目标项目名称（Ginloop 页面可见的项目名）或项目 id。" +
			"平台级全项目令牌留空时自动沿用上次推送的项目（首次无记录将返回已有项目列表供选择）；" +
			"存量单项目令牌留空自动使用绑定项目，跨项目返回 403。",
	}
	projectName := map[string]any{
		"type":        "string",
		"description": "可选：目标项目在 Ginloop 页面上可见的名称，语义同 project；若同时传 project 与 projectName 须指向同一项目。",
	}
	object := func(props map[string]any, required ...string) map[string]any {
		req := required
		if req == nil {
			req = []string{}
		}
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             req,
			"additionalProperties": false,
		}
	}
	defs := []map[string]any{
		{
			"name": ToolListProjects,
			"description": "列出 Ginloop 中已有的活跃项目（不含已归档项目），返回项目名称、项目 id、所属工作空间、最近 BRD 版本及是否为本令牌上次推送项目。" +
				"用于确认目标项目或切换推送目标；MCP 不支持自动新建项目，新项目请先在 Ginloop 工作台创建。",
			"inputSchema": object(map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "可选：按项目名称、项目 id 或工作空间名称关键字筛选（忽略大小写与全半角标点）。",
				},
			}),
		},
		{
			"name": ToolListBRDVersions,
			"description": "列出目标项目的元信息（projectName、brdPageUrl、latestVersion、latestExternalId/Version）与 BRD 版本线摘要。" +
				"可按项目名/ID 查询或留空沿用上次推送项目；只返回摘要，不返回正文，且不会改变上次推送项目记录。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
			}),
		},
		{
			"name": ToolGetBRDVersion,
			"description": "读取项目某一版 BRD 的正文 Markdown（project / projectName 可传项目名或留空沿用上次项目/绑定项目）。版本不存在或正文超过 1 MiB 时返回错误，不截断。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"version":     map[string]any{"type": "string", "description": "版本号，如 v0.1"},
			}, "version"),
		},
		{
			"name": ToolSubmitBRDDraft,
			"description": "把一份 BRD 正文作为一个**草稿版本**写进 Ginloop 已有项目（不自动新建项目；不自动确认，确认由人在 Ginloop 页面完成）。" +
				"留空项目参数时：若本令牌已记住上次推送项目则自动沿用，首次无记录则返回已有项目列表引导选择；指定项目推送成功后更新上次推送项目记录。" +
				"回执必含目标项目名称（projectName）、version、usedLastProject、templateCheck 摘要与 brdPageUrl。同时给出 externalId 与 externalVersion 时按「外部 id + 外部版本」幂等。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"text":        map[string]any{"type": "string", "description": "BRD 正文 Markdown，UTF-8，不超过 1 MiB"},
				"note":        map[string]any{"type": "string", "description": "保存说明，可选；缺省记为「WorkBuddy 经 MCP 提交草稿」"},
				"externalId": map[string]any{
					"type": "string", "description": "外部文档 id（可选，需与 externalVersion 同时给）",
				},
				"externalVersion": map[string]any{
					"type": "string", "description": "外部文档版本号（可选，需与 externalId 同时给）",
				},
				"source": map[string]any{
					"type": "string", "description": "外部来源标签，可缺省；缺省记为 WorkBuddy。它只描述出处，不改变「草稿」这一属性。",
				},
			}, "text"),
		},
		{
			"name": ToolGetBRDTemplate,
			"description": "只读获取 Ginloop 标准 BRD Markdown 模板、模板版本号及 7 个标准结构化章节规范（不落账）。",
			"inputSchema": object(map[string]any{
				"projectName": map[string]any{
					"type":        "string",
					"description": "可选：用于填充模板标题与背景示例的项目名称；留空使用默认示例名。",
				},
			}),
		},
		{
			"name": ToolCheckBRDTemplate,
			"description": "按 Ginloop 标准 BRD 模板对草稿正文执行纯只读确定性解析检查（不落账），返回 ready / complete / pbcLocked、各章节统计、缺失项与诊断问题，便于在 submit_brd_draft 前完成零告警自检。",
			"inputSchema": object(map[string]any{
				"text": map[string]any{
					"type":        "string",
					"description": "待校验的 BRD 正文 Markdown，合法 UTF-8（无 NUL 字节），非空且不超过 1 MiB。",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "可选：来源文件名，仅用于填充检查报告里的来源定位。",
				},
			}, "text"),
		},
	}
	defs = append(defs, unitArtifactToolDefinitions(project, projectName, object)...)
	return append(defs, prototypeToolDefinitions(project, projectName, object)...)
}