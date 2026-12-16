// Package connector 是「从外部系统拉一份文档」的最小 HTTP 契约。
//
// 它只做一件事：给定 Base URL、凭据与文档标识，发一次 GET，把
// {id, version, updatedAt, markdown} 读回来。它不读账本、不写事实、
// 不碰 Dapr——拉回来的东西怎么落成制品版本由 internal/bff 决定。
//
// 为什么定成一个明确的 HTTP 契约而不是直接对着 WorkBuddy 写：
//
//	本机 WorkBuddy 由两部分组成——~/WorkBuddy/<task-id>/ 的任务目录，
//	以及 http://127.0.0.1:50030/mcp 的 MCP 聚合代理。后者探测返回 401，
//	需要 WorkBuddy 自己的鉴权，仓库里没有它的凭据；也没有稳定的公开
//	HTTP 契约可以依赖。所以这里先把「怎么拉」定成契约，WorkBuddy 只是
//	其中一个 profile（TypeWorkBuddy），未与真实服务联调过的部分在
//	WorkBuddyContractNote 里逐条写明，不假装接通。
package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// 连接器类型。workbuddy 是本单的 profile；http 是通用外部系统。
// 新类型必须同时改这里的校验与 docs/CONNECTORS.md，不在别处另写一份。
const (
	TypeWorkBuddy = "workbuddy"
	TypeHTTP      = "http"
)

// 连接器能力：只登记「准备支持什么」，实际接入状态按能力逐一说明。
// 本单只实现 brd.read；其余能力允许登记，但调用入口明确回「未接入」。
const (
	CapabilityBRDRead     = "brd.read"
	CapabilityIssuesRead  = "issues.read"
	CapabilityStatusWrite = "status.write"
)

// 连通性检查与文档拉取的默认路径。两者都可以在连接器上单独覆盖，
// 也能用环境变量改全局默认（见 EnvPullPath / EnvTestPath）。
const (
	// DefaultPullPath 是拉取文档的接口路径模板。{id} 会被替换成文档标识。
	//
	// 契约形状（GET {baseURL}{pullPath}，Accept: application/json）：
	//   { "id": "brd-123", "version": "7", "updatedAt": "2026-12-15T10:00:00Z",
	//     "markdown": "# 需求\n…" }
	// 字段名固定；id 与 version 必填（version 是幂等键的一半），
	// updatedAt 缺省时落成空串并在回执里写明「外部未提供更新时间」。
	DefaultPullPath = "/api/v1/documents/{id}"

	// DefaultTestPath 是连通性检查探测的路径。探测的是「这个地址今天能不能连上」，
	// 不是「文档在不在」：401/403 说明可达但凭据没过，会如实这么说。
	DefaultTestPath = "/"

	// EnvPullPath / EnvTestPath 是全局默认覆盖；连接器自己的 PullPath / TestPath 优先。
	EnvPullPath = "I3_CONNECTOR_PULL_PATH"
	EnvTestPath = "I3_CONNECTOR_TEST_PATH"
)

// 文档正文上限与 BRD 正文一致（1 MiB）。超限直接拒绝，不截断——
// 截断后的正文看起来像一份完整文档，比报错更难发现。
const DocumentLimit = 1 << 20

// WorkBuddyContractNote 是页面上必须原样带出的口径。
//
// 这里只写已经核实过的事实：本机 MCP 聚合代理需要 WorkBuddy 自己的鉴权
// （探测 HTTP 401），仓库里没有凭据；没有公开文档描述它的拉取接口。
// 因此「WorkBuddy profile」= 下面这套通用 HTTP 契约 + 一个未经验证的
// 路径/鉴权假设，绝不等于「已接通 WorkBuddy」。
const WorkBuddyContractNote = "未接入真实 WorkBuddy 服务（缺鉴权与接口契约）：本机 MCP 聚合代理 " +
	"http://127.0.0.1:50030/mcp 探测返回 401，仓库内没有它的凭据，也没有公开的拉取接口文档。" +
	"当前按通用 HTTP 契约（GET BaseURL + 路径模板，Bearer 凭据，返回 id/version/updatedAt/markdown）调用，未与真实服务联调。"

// GenericContractNote 是通用 HTTP 连接器的口径。
const GenericContractNote = "按代码常量定义的最小 HTTP 契约调用；尚未与任何真实外部系统联调，" +
	"路径与字段以 docs/CONNECTORS.md 为准。"

// Document 是一次成功拉取的结果。
type Document struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	UpdatedAt string `json:"updatedAt"`
	Markdown  string `json:"markdown"`
}

// Error 是一次拉取/探测失败。Kind 是稳定分类，Detail 是真实原因原文
// （HTTP 状态、服务返回片段、网络错误），页面直接展示 Detail，不再包一层「未知错误」。
type Error struct {
	Kind   string // unauthorized | forbidden | notfound | timeout | network | invalid_json | not_utf8 | empty | too_large | bad_contract | status
	Status int
	Detail string
}

func (e *Error) Error() string { return e.Detail }

// 稳定的失败分类，接口回执与页面按它分组，但展示以 Detail 为准。
const (
	KindUnauthorized = "unauthorized"
	KindForbidden    = "forbidden"
	KindNotFound     = "notfound"
	KindTimeout      = "timeout"
	KindNetwork      = "network"
	KindInvalidJSON  = "invalid_json"
	KindNotUTF8      = "not_utf8"
	KindEmpty        = "empty"
	KindTooLarge     = "too_large"
	KindBadContract  = "bad_contract"
	KindStatus       = "status"
)

// Client 是某个已登记连接器的调用上下文。
type Client struct {
	HTTP     *http.Client
	BaseURL  string
	Token    string
	PullPath string // 可留空，走 DefaultPullPath / EnvPullPath
	TestPath string // 可留空，走 DefaultTestPath / EnvTestPath
}

func (c Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c Client) base() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return "", &Error{Kind: KindBadContract, Detail: "连接器没有填写 Base URL"}
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", &Error{Kind: KindBadContract, Detail: "Base URL 必须是 http(s) 地址：" + c.BaseURL}
	}
	return base, nil
}

func pullPath(client Client) string {
	if p := strings.TrimSpace(client.PullPath); p != "" {
		return p
	}
	return strings.TrimSpace(envOr(EnvPullPath, DefaultPullPath))
}

func testPath(client Client) string {
	if p := strings.TrimSpace(client.TestPath); p != "" {
		return p
	}
	return strings.TrimSpace(envOr(EnvTestPath, DefaultTestPath))
}

func (c Client) endpoint(template, id string) (string, error) {
	base, err := c.base()
	if err != nil {
		return "", err
	}
	p := strings.ReplaceAll(template, "{id}", url.PathEscape(id))
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return base + p, nil
}

// Fetch 按契约拉一份文档。失败返回 *Error，Detail 是真实原因。
func (c Client) Fetch(ctx context.Context, id string) (Document, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Document{}, &Error{Kind: KindBadContract, Detail: "缺少外部文档标识"}
	}
	endpoint, err := c.endpoint(pullPath(c), id)
	if err != nil {
		return Document{}, err
	}
	resp, err := c.do(ctx, endpoint)
	if err != nil {
		return Document{}, err
	}
	defer resp.Body.Close()
	if err := statusError(resp, id); err != nil {
		return Document{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, DocumentLimit+1))
	if err != nil {
		return Document{}, &Error{Kind: KindNetwork, Detail: "读取返回内容失败：" + err.Error()}
	}
	if len(raw) > DocumentLimit {
		return Document{}, &Error{Kind: KindTooLarge, Detail: fmt.Sprintf("文档超过 %d 字节上限", DocumentLimit)}
	}
	if !utf8.Valid(raw) {
		// 先判 UTF-8 再判 JSON：非法字节在 JSON 解析里会报一句看不懂的偏移，
		// 而人真正需要知道的是「对面给的不是 UTF-8」。
		return Document{}, &Error{Kind: KindNotUTF8, Detail: "返回内容不是 UTF-8 文本"}
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Document{}, &Error{Kind: KindInvalidJSON, Detail: "返回的不是契约描述的 JSON 对象：" + err.Error()}
	}
	if strings.TrimSpace(doc.ID) == "" || strings.TrimSpace(doc.Version) == "" {
		return Document{}, &Error{Kind: KindBadContract,
			Detail: "外部文档缺 id 或 version：没有版本号就无法判断「已是最新」还是「该新增一版」"}
	}
	if doc.ID != id {
		// 返回了另一份文档还照单收下，会把 A 的内容挂到 B 的出处上。
		return Document{}, &Error{Kind: KindBadContract,
			Detail: fmt.Sprintf("返回的文档 id（%s）与请求的（%s）不一致", doc.ID, id)}
	}
	if !utf8.ValidString(doc.Markdown) || bytes.IndexByte([]byte(doc.Markdown), 0) >= 0 {
		return Document{}, &Error{Kind: KindNotUTF8, Detail: "文档正文不是合法的 UTF-8 文本"}
	}
	if strings.TrimSpace(strings.TrimPrefix(doc.Markdown, "\ufeff")) == "" {
		return Document{}, &Error{Kind: KindEmpty, Detail: "文档正文为空"}
	}
	if len(doc.Markdown) > DocumentLimit {
		return Document{}, &Error{Kind: KindTooLarge, Detail: fmt.Sprintf("文档正文超过 %d 字节上限", DocumentLimit)}
	}
	return doc, nil
}

// Check 是连通性检查：对 TestPath 发一次真实 GET。
//
// 返回的 Error 说明「哪一步不通」：连不上、超时、凭据没过（401/403）、
// 路径不存在（404）、服务报错（5xx）。401/403 记为失败——可达不等于能用；
// 但 Detail 会写明「服务可达」，人据此知道该换凭据而不是换地址。
func (c Client) Check(ctx context.Context) error {
	endpoint, err := c.endpoint(testPath(c), "")
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, endpoint)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	detail := strings.TrimSpace(string(body))
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return &Error{Kind: KindUnauthorized, Status: resp.StatusCode,
			Detail: "服务可达，但凭据未通过（HTTP 401）" + excerpt(detail)}
	case http.StatusForbidden:
		return &Error{Kind: KindForbidden, Status: resp.StatusCode,
			Detail: "服务可达，但凭据无权限（HTTP 403）" + excerpt(detail)}
	case http.StatusNotFound:
		return &Error{Kind: KindNotFound, Status: resp.StatusCode,
			Detail: "服务可达，但探测路径不存在（HTTP 404）：" + endpoint}
	default:
		return &Error{Kind: KindStatus, Status: resp.StatusCode,
			Detail: fmt.Sprintf("服务返回 HTTP %d%s", resp.StatusCode, excerpt(detail))}
	}
}

// TestPathHint 给出这次探测用的路径，回执里带上，免得人猜「探的是哪儿」。
func (c Client) TestPathHint() string {
	p := testPath(c)
	if p == "" {
		return "/"
	}
	return p
}

func (c Client) do(ctx context.Context, endpoint string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &Error{Kind: KindBadContract, Detail: "请求地址无效：" + err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	if c.Token != "" {
		// 凭据只走请求头，不拼进 URL：URL 会进入日志与错误回显。
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, transportError(ctx, endpoint, err)
	}
	return resp, nil
}

func transportError(ctx context.Context, endpoint string, err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) ||
		errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &Error{Kind: KindTimeout, Detail: "连接超时：" + endpoint + "（" + err.Error() + "）"}
	}
	return &Error{Kind: KindNetwork, Detail: "连不上 " + endpoint + "：" + err.Error()}
}

func statusError(resp *http.Response, id string) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	detail := strings.TrimSpace(string(body))
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return &Error{Kind: KindUnauthorized, Status: resp.StatusCode,
			Detail: "凭据无效或已过期（HTTP 401）" + excerpt(detail)}
	case http.StatusForbidden:
		return &Error{Kind: KindForbidden, Status: resp.StatusCode,
			Detail: "凭据无权读取该文档（HTTP 403）" + excerpt(detail)}
	case http.StatusNotFound:
		return &Error{Kind: KindNotFound, Status: resp.StatusCode,
			Detail: "文档 " + id + " 不存在（HTTP 404）" + excerpt(detail)}
	default:
		return &Error{Kind: KindStatus, Status: resp.StatusCode,
			Detail: fmt.Sprintf("拉取失败（HTTP %d）%s", resp.StatusCode, excerpt(detail))}
	}
}

func excerpt(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > 200 {
		r = r[:200]
	}
	return "：" + string(r)
}

// NormalizeType 校验连接器类型。
func NormalizeType(t string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case TypeWorkBuddy:
		return TypeWorkBuddy, nil
	case TypeHTTP, "":
		return TypeHTTP, nil
	default:
		return "", fmt.Errorf("连接器类型只能是 %s 或 %s", TypeHTTP, TypeWorkBuddy)
	}
}

// NormalizeCapabilities 校验并去重能力列表，保持登记顺序。
func NormalizeCapabilities(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if c != CapabilityBRDRead && c != CapabilityIssuesRead && c != CapabilityStatusWrite {
			return nil, fmt.Errorf("未知的连接器能力 %q", c)
		}
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out, nil
}

func envOr(key, fallback string) string {
	// 单独一层是为了让默认值集中在本文件；调用方不需要知道环境变量名。
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
