// Package dapr 是 BFF 与 sidecar 之间唯一的一层：只做协议翻译，不放业务判断。
//
// 为什么不用 go-sdk：这里只需要 5 个 HTTP 端点（state CAS / publish /
// workflow start / raiseEvent / get），标准库足够，少一层版本耦合。
package dapr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// ErrConflict 表示状态写入的 etag 不匹配（并发写输家）。
var ErrConflict = errors.New("dapr: state etag conflict")

// ErrWriteBlocked 表示当前实例已失去写入授权（如私有演示实例未持证或失证），拒绝发出写请求。
// 它不是 sidecar 失联，调用方与 store.Append 不得把它当作瞬态网络错误重试。
var ErrWriteBlocked = errors.New("dapr: 写入已被实例租约拦截")

// WriteGuard 在每次写操作发出前校验写权，并返回绑定租约生命周期的上下文与收尾函数。
// 为 nil 时不设额外写拦截，保持默认部署行为不变。
type WriteGuard func(ctx context.Context) (writeCtx context.Context, release func(), err error)

// ErrDown 表示重试之后仍然连不上 sidecar（#55）。
// 它与「账本坏了」（哈希链断裂等）是两件事：前者等一会儿就好，后者等多久都好不了。
// 调用方据此回 503 + retryable，而不是 500。
var ErrDown = errors.New("dapr: sidecar 失联")

// Unreachable 判断一次状态读写是不是「连不上 sidecar」。
// 连接被拒、sidecar 在重启、3xx/5xx 都属于可重试；业务语义错误（409 等）不算。
// 调用方据此决定等一下再试，而不是当成账本坏了。
func Unreachable(err error) bool {
	if err == nil || errors.Is(err, ErrWriteBlocked) {
		return false
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connect: connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, ": 500 ") ||
		strings.Contains(msg, ": 503 ")
}

// Client 是 Dapr sidecar 的 HTTP 客户端。
type Client struct {
	base       string
	http       *http.Client
	writeGuard atomic.Pointer[WriteGuard]
}

func New(baseURL string) *Client {
	return &Client{
		base: baseURL,
		http: &http.Client{Timeout: 30 * time.Second},
	}
}

// SetWriteGuard 为所有写路径（状态写/删/事务、发布事件、工作流变更）安装写权闸门。
func (c *Client) SetWriteGuard(fn WriteGuard) {
	if fn == nil {
		c.writeGuard.Store(nil)
		return
	}
	c.writeGuard.Store(&fn)
}

// CloseIdleConnections 主动关闭空闲连接，配合失证后的断写与收尾。
func (c *Client) CloseIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

func (c *Client) beginWrite(ctx context.Context) (context.Context, func(), error) {
	g := c.writeGuard.Load()
	if g == nil || *g == nil {
		return ctx, func() {}, nil
	}
	return (*g)(ctx)
}

// unwrapWriteErr 在写请求因租约失证被中断时解包 *url.Error，避免被 Unreachable 误判为可重试抖动。
func unwrapWriteErr(wctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if wctx != nil && wctx.Err() != nil {
		if cause := context.Cause(wctx); errors.Is(cause, ErrWriteBlocked) {
			return cause
		}
	}
	return err
}

// GetState 读一个键，返回原始 JSON 与 etag。键不存在时 etag 为空、raw 为 nil。
//
// 这是读路径唯一的出口：连不上 sidecar 时先重试（见 retryRead），
// 重试完还不行就返回包着 ErrDown 的错误（#55）。
func (c *Client) GetState(ctx context.Context, store, key string) (raw []byte, etag string, err error) {
	err = c.retryRead(ctx, func() (e error) {
		raw, etag, e = c.getStateOnce(ctx, store, key)
		return e
	})
	return raw, etag, err
}

// retryRead 是读路径的重试：只对「连不上」重试，业务错误（404/409/哈希链）一次就回。
//
// 为什么不重试写：写已经有 CAS + 幂等键兜底，而且重试写会让「到底落了几次」
// 变模糊；读不一样——读失败了页面就白屏，重试一次的代价远小于一次白屏。
// 为什么是 3 次 × 100ms：sidecar 重启的窗口通常是几百毫秒到两秒，
// 3 次能吃掉绝大多数瞬时抖动；真连不上时也不能让一个请求卡住几十秒。
func (c *Client) retryRead(ctx context.Context, fn func() error) error {
	const attempts = 3
	var err error
	for i := 1; i <= attempts; i++ {
		err = fn()
		if err == nil || !Unreachable(err) {
			return err
		}
		if i == attempts {
			break
		}
		select {
		case <-ctx.Done():
			// 客户端已经走了：它不会再读这个响应，重试没有意义。
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("%w：%v", ErrDown, err)
}

// FailHint 把 sidecar 失联说成「等一会儿再试」，给人一句话而不是一串 url.Error。
func FailHint(err error) string {
	if errors.Is(err, ErrDown) {
		return "与账本失联，正在重连（Dapr sidecar 连不上，已自动重试）"
	}
	return ""
}

func (c *Client) getStateOnce(ctx context.Context, store, key string) (raw []byte, etag string, err error) {
	u := fmt.Sprintf("%s/v1.0/state/%s/%s", c.base, url.PathEscape(store), url.PathEscape(key))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusNoContent || len(body) == 0 || string(body) == "null" {
		return nil, resp.Header.Get("ETag"), nil
	}
	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("dapr get state %s/%s: %d %s", store, key, resp.StatusCode, body)
	}
	return body, resp.Header.Get("ETag"), nil
}

// ConcurrencyFirstWrite 是 Dapr 状态写入的并发模型名。
// 取值必须是 Dapr 认的那三个（Dapr 源码 pkg/api/grpc/util.go）：
//   - "first-write" ：带 etag 时 etag 不匹配则 409（我们要的就是这个）
//   - "last-write"  ：无条件覆盖
//
// 注意不能写成 "first-write-wins"——那是概念名，不是协议值，Dapr 会直接 500。
const ConcurrencyFirstWrite = "first-write"

// SetState 写一个键。etag 非空时启用 first-write：不匹配返回 ErrConflict。
// 返回写入后的新 etag（供调用方继续 CAS）。
func (c *Client) SetState(ctx context.Context, store, key string, value any, etag string) (string, error) {
	if err := c.putState(ctx, store, key, value, etag); err != nil {
		return "", err
	}
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	// Dapr 在写入响应里不回 etag，读回一次拿到新 etag。
	_, newETag, err := c.GetState(wctx, store, key)
	return newETag, unwrapWriteErr(wctx, err)
}

// CreateState 使用初始 ETag 0 领取单键写入权。调用方无需继续更新 ETag，也不依赖写后 GET。
func (c *Client) CreateState(ctx context.Context, store, key string, value any) error {
	return c.putState(ctx, store, key, value, "0")
}

func (c *Client) putState(ctx context.Context, store, key string, value any, etag string) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	item := map[string]any{
		"key":   key,
		"value": value,
		"options": map[string]any{
			"concurrency": ConcurrencyFirstWrite,
			"consistency": "strong",
		},
	}
	if etag != "" {
		item["etag"] = etag
	}
	body, err := json.Marshal([]any{item})
	if err != nil {
		return err
	}
	u := fmt.Sprintf("%s/v1.0/state/%s", c.base, url.PathEscape(store))
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusConflict {
		return ErrConflict
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("dapr set state %s/%s: %d %s", store, key, resp.StatusCode, respBody)
	}
	return nil
}

// DeleteState 删一个键。MCP 令牌吊销、连接器凭据轮换用得上（Gitee #IL367H）。
//
// 删除不是幂等写：键已经不存在时 Dapr 回 204（部分版本回 404），两者都按成功处理——
// 调用方要的是「这一格现在没有东西」，而不是「我删的时候它还在」。
func (c *Client) DeleteState(ctx context.Context, store, key string) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	u := fmt.Sprintf("%s/v1.0/state/%s/%s", c.base, url.PathEscape(store), url.PathEscape(key))
	req, err := http.NewRequestWithContext(wctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return fmt.Errorf("dapr delete state %s/%s: %d %s", store, key, resp.StatusCode, body)
}

// Publish 发一条事件。失败不阻断主流程，由调用方决定是否忽略。
func (c *Client) Publish(ctx context.Context, pubsub, topic string, data any) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	u := fmt.Sprintf("%s/v1.0/publish/%s/%s", c.base, url.PathEscape(pubsub), url.PathEscape(topic))
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// 结构化 CloudEvent 已含业务 ID，普通 JSON 则沿用 sidecar 自动封装。
	if _, ok := data.(interface{ IsCloudEvent() }); ok {
		req.Header.Set("Content-Type", "application/cloudevents+json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fmt.Errorf("dapr publish %s/%s: %d %s", pubsub, topic, resp.StatusCode, b)
	}
	return nil
}

// AppConnection 是 sidecar 认为「应用在哪」的那一小段元数据。
//
// pubsub 事件、actor 回调都往这里投。它和本进程实际监听的端口是两件事：
// sidecar 由 docker-compose 固定成 8080，业务进程若监听别的端口，
// 事件就会投到别处（验收里表现为「一条都没收到」，很难看出原因）。
type AppConnection struct {
	Port    int    `json:"port"`
	Address string `json:"channelAddress"`
	// AppID 是 sidecar 的 app-id：workflow 注册表就挂在它名下（#60）。
	AppID string `json:"appID"`
}

// AppConnection 读 sidecar 的 app 连接配置。读不到（sidecar 没起、版本不认）时返回错误，
// 调用方据此区分「没配」与「配错了」。
func (c *Client) AppConnection(ctx context.Context) (ac AppConnection, err error) {
	err = c.retryRead(ctx, func() error {
		ac, err = c.appConnectionOnce(ctx)
		return err
	})
	return ac, err
}

func (c *Client) appConnectionOnce(ctx context.Context) (AppConnection, error) {
	var zero AppConnection
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1.0/metadata", nil)
	if err != nil {
		return zero, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return zero, fmt.Errorf("dapr metadata: %d %s", resp.StatusCode, body)
	}
	var m struct {
		AppConnectionProperties AppConnection `json:"appConnectionProperties"`
		// sidecar 的 /v1.0/metadata 把 app-id 放在顶层字段 id（不是 appID）。
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return zero, fmt.Errorf("dapr metadata 解析失败：%w", err)
	}
	if m.AppConnectionProperties.AppID == "" {
		m.AppConnectionProperties.AppID = m.ID
	}
	return m.AppConnectionProperties, nil
}

// StartWorkflow 启动 workflow 实例，并把 Dapr 的实例冲突统一为 ErrConflict。
func (c *Client) StartWorkflow(ctx context.Context, component, workflow, instanceID string, input any) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	u := fmt.Sprintf("%s/v1.0/workflows/%s/%s/start?instanceID=%s",
		c.base, url.PathEscape(component), url.PathEscape(workflow), url.QueryEscape(instanceID))
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusConflict ||
		(resp.StatusCode == http.StatusInternalServerError && workflowAlreadyExists(respBody, instanceID)) {
		return ErrConflict
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("dapr start workflow %s: %d %s", instanceID, resp.StatusCode, respBody)
	}
	return nil
}

// 一些 sidecar 把 gRPC AlreadyExists 包装为 HTTP 500。只识别本次实例，保留其他启动错误。
func workflowAlreadyExists(body []byte, instanceID string) bool {
	var response struct {
		ErrorCode string `json:"errorCode"`
		Message   string `json:"message"`
	}
	if json.Unmarshal(body, &response) != nil || response.ErrorCode != "ERR_START_WORKFLOW" {
		return false
	}
	_, rpc, ok := strings.Cut(response.Message, "rpc error: code = ")
	if !ok {
		return false
	}
	code, detail, ok := strings.Cut(rpc, " desc = ")
	return ok && code == "AlreadyExists" && detail == "an active workflow with ID '"+instanceID+"' already exists"
}

// RaiseEvent 把人的决定送回挂起的 workflow。
// 注意：payload 只是「事实 ID + 决定」，不是权限凭据——
// 谁有权决定，在 BFF 侧已经判定过了。
func (c *Client) RaiseEvent(ctx context.Context, component, instanceID, event string, payload any) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	u := fmt.Sprintf("%s/v1.0/workflows/%s/%s/raiseEvent/%s",
		c.base, url.PathEscape(component), url.PathEscape(instanceID), url.PathEscape(event))
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fmt.Errorf("dapr raise event %s: %d %s", instanceID, resp.StatusCode, b)
	}
	return nil
}

// WorkflowStatus 是 get workflow 返回里我们关心的字段。
type WorkflowStatus struct {
	InstanceID    string `json:"instanceID"`
	RuntimeStatus string `json:"runtimeStatus"`
	Properties    struct {
		DaprWorkflowVersion string          `json:"dapr.workflow.version"`
		DaprWorkflowInput   json.RawMessage `json:"dapr.workflow.input"`
		// 失败原因放在 properties 里（"workflow named 'X' is not registered" 就在这）。
		DaprFailureMessage string `json:"dapr.workflow.failure.error_message"`
	} `json:"properties"`
}

// DaprStatus 把 Dapr 的终态翻成人能读懂的一句话；失败时优先给 sidecar 的原话。
func (st *WorkflowStatus) DaprStatus() string {
	if st == nil {
		return ""
	}
	if st.Properties.DaprFailureMessage != "" {
		return st.RuntimeStatus + "：" + st.Properties.DaprFailureMessage
	}
	return st.RuntimeStatus
}

// GetWorkflow 查询实例状态。Dapr 确认实例不存在时返回 (nil, nil)。
//
// 读路径同样带重试（#55）：对账时一次抖动不该被当成「实例不存在」。
func (c *Client) GetWorkflow(ctx context.Context, component, instanceID string) (st *WorkflowStatus, err error) {
	err = c.retryRead(ctx, func() error {
		st, err = c.getWorkflowOnce(ctx, component, instanceID)
		return err
	})
	return st, err
}

func (c *Client) getWorkflowOnce(ctx context.Context, component, instanceID string) (*WorkflowStatus, error) {
	u := fmt.Sprintf("%s/v1.0/workflows/%s/%s", c.base, url.PathEscape(component), url.PathEscape(instanceID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusNotFound {
		// 路由和代理也可能返回 404，只有 Dapr 的实例错误码能确认实例不存在。
		var failure struct {
			Code string `json:"errorCode"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Code == "ERR_INSTANCE_ID_NOT_FOUND" {
			return nil, nil
		}
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("dapr get workflow %s: %d %s", instanceID, resp.StatusCode, body)
	}
	var st WorkflowStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// TerminateWorkflow 终止实例（用于「退回修改」）。
func (c *Client) TerminateWorkflow(ctx context.Context, component, instanceID string) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	u := fmt.Sprintf("%s/v1.0/workflows/%s/%s/terminate",
		c.base, url.PathEscape(component), url.PathEscape(instanceID))
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fmt.Errorf("dapr terminate %s: %d %s", instanceID, resp.StatusCode, b)
	}
	return nil
}

// PurgeWorkflow 彻底清理已终态的 Dapr Workflow 实例历史与 actor 状态（#IL7NK9）。
// 实例不存在（404）或尚未存在时按幂等成功返回。
func (c *Client) PurgeWorkflow(ctx context.Context, component, instanceID string) error {
	if c == nil || strings.TrimSpace(instanceID) == "" {
		return nil
	}
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	u := fmt.Sprintf("%s/v1.0/workflows/%s/%s/purge",
		c.base, url.PathEscape(component), url.PathEscape(instanceID))
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode < 300 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	// 部分 Dapr 版本对不存在或已清除的实例返回 500 + no such instance / not found。
	low := strings.ToLower(string(b))
	if strings.Contains(low, "no such instance") || strings.Contains(low, "not found") || strings.Contains(low, "err_instance_id_not_found") {
		return nil
	}
	return fmt.Errorf("dapr purge %s: %d %s", instanceID, resp.StatusCode, b)
}
