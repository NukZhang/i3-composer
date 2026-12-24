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
	DefaultServerName = "jincheng"
	// DefaultServerVersion 与 web/package.json 的产品版本同口径；装配方可以覆盖。
	DefaultServerVersion = "0.3.0"

	// DefaultMaxBody 是单次 JSON-RPC 请求体的上限。BRD 正文上限 1 MiB，
	// JSON 可以把一个字节转义成六个字节，所以留 6 MiB + 说明字段的余量。
	DefaultMaxBody = 6*(1<<20) + (600 << 10)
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

// 五个工具名。工具是「WorkBuddy 里的 AI 读写、获取模板与校验锦程 BRD」的唯一入口。
const (
	ToolListBRDVersions  = "list_brd_versions"
	ToolGetBRDVersion    = "get_brd_version"
	ToolSubmitBRDDraft   = "submit_brd_draft"
	ToolGetBRDTemplate   = "get_brd_template"
	ToolCheckBRDTemplate = "check_brd_template"
)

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
type DraftResult struct {
	Project       string                `json:"project"`
	ProjectName   string                `json:"projectName,omitempty"`
	V             string                `json:"version"`
	Unchanged     bool                  `json:"unchanged"`
	Source        string                `json:"source"`
	External      *ExternalRef          `json:"external,omitempty"`
	TemplateCheck *DraftTemplateSummary `json:"templateCheck,omitempty"`
	BRDPageURL    string                `json:"brdPageUrl,omitempty"`
	Message       string                `json:"message"`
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

// TemplateDoc 是 get_brd_template 的返回载荷：模板版本、默认文件名、正文与章节规范。
type TemplateDoc struct {
	Version  string            `json:"version"`
	Filename string            `json:"filename"`
	Markdown string            `json:"markdown"`
	Sections []TemplateSection `json:"sections"`
}

// Service 是工具语义的落点。锦程里由 BFF 实现，复用既有 BRD 写入、模板与校验路径。
//
// 约定：实现返回的 error 文本会原样进 tools/call 的 content（isError=true），
// 所以错误信息必须说清「是什么失败」，不能是「失败」两个字。
type Service interface {
	ListBRDVersions(ctx context.Context, project string) ([]VersionSummary, error)
	GetBRDVersion(ctx context.Context, project, version string) (VersionText, error)
	SubmitBRDDraft(ctx context.Context, project string, in DraftInput) (DraftResult, error)
	GetBRDTemplate(ctx context.Context, projectName string) (TemplateDoc, error)
	CheckBRDTemplate(ctx context.Context, text, file string) (any, error)
}

// Scope 是本次请求的令牌范围。Project 非空时，工具参数留空即自动绑定该项目；
// 若调用方传入项目 ID 或页面可见项目名称，必须与令牌绑定项目一致，否则 403 防误推。
type Scope struct {
	TokenID     string
	Project     string
	ProjectName string
	BRDPageURL  string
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
		"instructions": "锦程 · 项目 BRD 读写与模板校验。" +
			"所有读写工具的 project / projectName 均可留空（自动解析为当前连接器绑定的项目），" +
			"也可直接传锦程页面上可见的项目名称用于防误推校验，无需记忆项目 ID。" +
			"建议先无参调用 list_brd_versions 获取绑定项目名称、版本线与页面路径；" +
			"get_brd_template 获取标准 BRD 模板与章节规范；check_brd_template 按模板做只读完整性体检（不落账）；" +
			"submit_brd_draft 只落一版草稿，确认由人在锦程页面完成，工具不会替你确认。",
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
			message: fmt.Sprintf("当前连接器绑定的是项目「%s」（%s），与指定的「%s」不一致，已拦截操作以防误推。请确认目标项目名称，或在锦程为目标项目重新生成连接器令牌。",
				scope.ProjectName, scope.Project, given),
		}
	}
	return &failure{
		status:  http.StatusForbidden,
		code:    CodeForbidden,
		message: fmt.Sprintf("令牌绑定项目 %s，不能访问项目 %s", scope.Project, given),
	}
}

// scopeProject 合并工具参数（project / projectName）与令牌范围：
// 两者都留空时自动解析为令牌绑定的项目；提供项目 ID 或页面可见项目名称时，
// 核对是否与令牌绑定项目一致，不一致返回 403 并明确告知当前实际绑定的项目名称以防误推。
func scopeProject(argProject, argProjectName string, scope Scope) (string, *failure) {
	argProject = strings.TrimSpace(argProject)
	argProjectName = strings.TrimSpace(argProjectName)
	if scope.Project != "" {
		matchesBound := func(candidate string) bool {
			if candidate == scope.Project {
				return true
			}
			return scope.ProjectName != "" && projectNameMatches(candidate, scope.ProjectName)
		}
		if argProject != "" && !matchesBound(argProject) {
			return "", projectMismatchFailure(scope, argProject)
		}
		if argProjectName != "" && !matchesBound(argProjectName) {
			return "", projectMismatchFailure(scope, argProjectName)
		}
		return scope.Project, nil
	}
	if argProject != "" && argProjectName != "" {
		if argProject != argProjectName && normalizeProjectLabel(argProject) != normalizeProjectLabel(argProjectName) {
			return "", rpcFail(CodeInvalidParams, "project（%s）与 projectName（%s）不一致，请只传一个或保持一致", argProject, argProjectName)
		}
		return argProject, nil
	}
	if argProject != "" {
		return argProject, nil
	}
	if argProjectName != "" {
		return argProjectName, nil
	}
	return "", rpcFail(CodeInvalidParams, "缺少 project（项目名称或项目 id）")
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
	case ToolListBRDVersions:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
		}
		if fail := decodeArgs(p.Arguments, &args); fail != nil {
			return nil, fail
		}
		project, fail := scopeProject(args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail
		}
		versions, err := s.Service.ListBRDVersions(ctx, project)
		if err != nil {
			return toolError(err), nil
		}
		view, err := storeListPayload(project, scope, versions)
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
		project, fail := scopeProject(args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail
		}
		version := strings.TrimSpace(args.Version)
		if version == "" {
			return nil, rpcFail(CodeInvalidParams, "get_brd_version 缺少 version（如 v0.1）")
		}
		doc, err := s.Service.GetBRDVersion(ctx, project, version)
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
		project, fail := scopeProject(args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail
		}
		if args.Text == nil {
			return nil, rpcFail(CodeInvalidParams, "submit_brd_draft 缺少 text（BRD 正文 Markdown）")
		}
		externalID := strings.TrimSpace(args.ExternalID)
		externalVersion := strings.TrimSpace(args.ExternalVersion)
		if (externalID == "") != (externalVersion == "") {
			return nil, rpcFail(CodeInvalidParams, "externalId 与 externalVersion 需要同时提供，否则无法判幂等")
		}
		result, err := s.Service.SubmitBRDDraft(ctx, project, DraftInput{
			Project: project, Text: *args.Text, Note: args.Note,
			ExternalID: externalID, ExternalVersion: externalVersion, Source: strings.TrimSpace(args.Source),
		})
		if err != nil {
			return toolError(err), nil
		}
		if result.ProjectName == "" && scope.ProjectName != "" {
			result.ProjectName = scope.ProjectName
		}
		if result.BRDPageURL == "" && scope.BRDPageURL != "" {
			result.BRDPageURL = scope.BRDPageURL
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
		// MCP 规定未知工具名按「参数不合法」处理（-32602），不是「方法不存在」。
		return nil, rpcFail(CodeInvalidParams, "未知工具 %q；可用工具：%s、%s、%s、%s、%s",
			p.Name, ToolListBRDVersions, ToolGetBRDVersion, ToolSubmitBRDDraft, ToolGetBRDTemplate, ToolCheckBRDTemplate)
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

func storeListPayload(project string, scope Scope, versions []VersionSummary) (string, error) {
	if versions == nil {
		versions = []VersionSummary{}
	}
	payload := struct {
		Project               string           `json:"project"`
		ProjectID             string           `json:"projectId"`
		ProjectName           string           `json:"projectName,omitempty"`
		Versions              []VersionSummary `json:"versions"`
		Current               string           `json:"current,omitempty"`
		LatestVersion         string           `json:"latestVersion,omitempty"`
		LatestExternalID      string           `json:"latestExternalId,omitempty"`
		LatestExternalVersion string           `json:"latestExternalVersion,omitempty"`
		BRDPageURL            string           `json:"brdPageUrl,omitempty"`
	}{
		Project:     project,
		ProjectID:   project,
		ProjectName: scope.ProjectName,
		Versions:    versions,
		BRDPageURL:  scope.BRDPageURL,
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

// ToolDefinitions 是五张工具名片的唯一来源：协议层 tools/list、文档与测试都读它。
func ToolDefinitions() []map[string]any {
	project := map[string]any{
		"type":        "string",
		"description": "可选：目标项目名称（锦程页面可见的项目名）或项目 id；留空自动使用当前连接器绑定的项目。若与绑定项目不一致，将拒绝操作以防误推。",
	}
	projectName := map[string]any{
		"type":        "string",
		"description": "可选：目标项目在锦程页面上可见的名称，用于防误推校验；留空自动使用当前连接器绑定的项目。",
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
	return []map[string]any{
		{
			"name": ToolListBRDVersions,
			"description": "列出当前连接器绑定项目的元信息（projectName、brdPageUrl、latestVersion、latestExternalId/Version）与 BRD 版本线摘要。" +
				"支持无参调用，无需记忆项目 ID；只返回摘要，不返回正文。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
			}),
		},
		{
			"name": ToolGetBRDVersion,
			"description": "读取项目某一版 BRD 的正文 Markdown（project / projectName 留空自动使用绑定项目）。版本不存在或正文超过 1 MiB 时返回错误，不截断。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"version":     map[string]any{"type": "string", "description": "版本号，如 v0.1"},
			}, "version"),
		},
		{
			"name": ToolSubmitBRDDraft,
			"description": "把一份 BRD 正文作为一个**草稿版本**写进锦程（project / projectName 留空自动写入当前连接器绑定项目，也可传页面可见项目名做防误推校验；不自动确认，确认由人在锦程页面完成）。" +
				"回执包含 projectName、version、templateCheck 摘要与 brdPageUrl。同时给出 externalId 与 externalVersion 时按「外部 id + 外部版本」幂等。",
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
			"description": "只读获取锦程标准 BRD Markdown 模板、模板版本号及 7 个标准结构化章节规范（不落账）。",
			"inputSchema": object(map[string]any{
				"projectName": map[string]any{
					"type":        "string",
					"description": "可选：用于填充模板标题与背景示例的项目名称；留空使用默认示例名。",
				},
			}),
		},
		{
			"name": ToolCheckBRDTemplate,
			"description": "按锦程标准 BRD 模板对草稿正文执行纯只读确定性解析检查（不落账），返回 ready / complete / pbcLocked、各章节统计、缺失项与诊断问题，便于在 submit_brd_draft 前完成零告警自检。",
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
}