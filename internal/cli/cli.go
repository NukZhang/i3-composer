// Package cli 是工作台的薄命令行外壳（Gitee #IL1BYU / ISS-15）。
//
// 它只做三件事：拼 URL、带会话 Cookie、把服务端的 JSON 投影成一行行文本。
// 业务判断一律留在 BFF：作业能不能发起、拍板能不能落账、谁有权限，
// 命令行不重判一遍，否则同一件事就有了两套真相（宪法 I / II）。
//
// 为什么不自己实现会话签名：`i3_sess` 是 HMAC-SHA256(role) 的签名值，
// 密钥在服务端（SESSION_KEY），没配时 `NewSessions` 还会用进程内随机密钥——
// 命令行既拿不到也不该拿。仓库已有的签发口就是 `POST /api/role`（页面切角色
// 走的是同一条），所以这里要么复用别人签好的 Cookie，要么用同一条接口现签。
// 谁签就给谁：`reqCtx` 只认会话 Cookie，命令行的权限因此与页面一字不差。
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 默认值只在没给 --base / 环境变量时生效。
const (
	defaultBase   = "http://127.0.0.1:8080"
	envBase       = "I3_BASE_URL"
	envCookie     = "I3_SESSION_COOKIE"
	envRole       = "I3_SESSION_ROLE"
	sessionCookie = "i3_sess"
)

// usageError 表示参数写错了。它与「服务端拒了」分开，调用方据此回 2 而不是 1。
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return usageError{msg: fmt.Sprintf(format, args...)}
}

// statusError 是服务端回的非 2xx。带上状态码，调用方与测试都能据此分辨
// 「越权 403」和「参数 400」，不需要解析错误文案。
type statusError struct {
	Code    int
	Method  string
	Path    string
	Message string
}

func (e *statusError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s %s：HTTP %d：%s", e.Method, e.Path, e.Code, e.Message)
	}
	return fmt.Sprintf("%s %s：HTTP %d", e.Method, e.Path, e.Code)
}

// client 是一次命令调用的 HTTP 客户端。
//
// cookie 与 role 的关系：给了 cookie 就直接用（调用方别处签好的）；
// 没给 cookie 但给了 role，就用 `POST /api/role` 现签一个。两者都不给时
// 请求不带 Cookie，服务端按访客处理——需要签名会话的接口会回 403，
// 这正是「权限与页面一致」应有的表现，而不是命令行自己补一个万能身份。
type client struct {
	base   string
	hc     *http.Client
	cookie string
	role   string
}

func newClient(base, cookie, role string) *client {
	return &client{
		base:   strings.TrimRight(base, "/"),
		hc:     &http.Client{Timeout: 30 * time.Second},
		cookie: strings.TrimSpace(cookie),
		role:   strings.TrimSpace(role),
	}
}

// ensureSession 只在「没 Cookie、给了角色」时签发一次。
func (c *client) ensureSession(ctx context.Context) error {
	if c.cookie != "" || c.role == "" {
		return nil
	}
	body, err := json.Marshal(map[string]string{"role": c.role})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/role", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &statusError{Code: resp.StatusCode, Method: http.MethodPost, Path: "/api/role",
			Message: problemText(raw)}
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == sessionCookie {
			c.cookie = cookie.Value
			return nil
		}
	}
	return errors.New("服务端没有签发会话：POST /api/role 未返回 " + sessionCookie)
}

// do 打一个既有接口，把响应解到 out。path 是已拼好的相对路径，query 另行传入，
// 免得调用方在每处都手写 escape。
func (c *client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	if err := c.ensureSession(ctx); err != nil {
		return err
	}
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != "" {
		// 允许调用方传整条 "i3_sess=..."，也允许只传值。
		if strings.Contains(c.cookie, "=") && strings.HasPrefix(c.cookie, sessionCookie+"=") {
			req.Header.Set("Cookie", c.cookie)
		} else {
			req.Header.Set("Cookie", sessionCookie+"="+c.cookie)
		}
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &statusError{Code: resp.StatusCode, Method: method, Path: path, Message: problemText(raw)}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("服务端响应不是可解析的 JSON：%w", err)
	}
	return nil
}

// problemText 只取 BFF 统一的 {"error": "..."} 文案；解析不出来就留空，
// 命令行的错误信息不自己发明措辞。
func problemText(raw []byte) string {
	var problem struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &problem) == nil {
		return problem.Error
	}
	return ""
}

// authFlags 是三段命令共用的会话参数。
type authFlags struct {
	base   string
	cookie string
	role   string
}

// bind 把会话参数挂到子命令的 FlagSet 上。
func (a *authFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&a.base, "base", "", "服务地址，默认取 "+envBase+" 或 "+defaultBase)
	fs.StringVar(&a.cookie, "cookie", "", "已有会话 Cookie 的值（i3_sess），默认取 "+envCookie)
	fs.StringVar(&a.role, "role", "", "没有 Cookie 时用 POST /api/role 现签的角色（BA/PA/DA/SA），默认取 "+envRole)
}

func (a *authFlags) resolve(getenv func(string) string) (base, cookie, role string) {
	base = strings.TrimSpace(a.base)
	if base == "" {
		base = strings.TrimSpace(getenv(envBase))
	}
	if base == "" {
		base = defaultBase
	}
	cookie = strings.TrimSpace(a.cookie)
	if cookie == "" {
		cookie = strings.TrimSpace(getenv(envCookie))
	}
	role = strings.TrimSpace(a.role)
	if role == "" {
		role = strings.TrimSpace(getenv(envRole))
	}
	return base, cookie, role
}

// usage 打印总体用法。三段子命令的细节由各自的 FlagSet 输出。
func usage(w io.Writer) {
	fmt.Fprint(w, `i3 是工作台的薄命令行外壳：只调既有 HTTP 接口，权限与页面同一条会话链。

用法：
  i3 run start  --project P --unit U --generation G [--confirmation-seq N] [--request-id ID]
  i3 run watch  [--project P] [--interval 2s]
  i3 run facts  --unit U [--limit N] [--pbc 账本名]
  i3 run decide --dispatch super-<会话> [--decision D --resolution approved --reason 理由]

通用参数：
  --base    服务地址（默认 `+envBase+` 或 `+defaultBase+`）
  --cookie  已有 i3_sess 的值（默认 `+envCookie+`）
  --role    没有 Cookie 时用 POST /api/role 现签（默认 `+envRole+`）

命令行的权限就是 Cookie 的权限：不传 Cookie 或角色时按访客走，
需要签名会话的接口会和服务端一样回 403，命令行不会自己补一个身份。
`)
}
