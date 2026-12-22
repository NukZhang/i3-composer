package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/zhangkun/i3-composer/internal/bff"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	demoSocket    = "/run/i3-private/lease.sock"
	demoMarker    = "i3-demo-proof-v1"
	demoTimeout   = 4 * time.Second
	demoHeartbeat = 5 * time.Second
	demoAPI       = "/dapr.proto.runtime.v1.Dapr/"
)

var (
	demoName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	demoToken    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errDemoProof = errors.New("私有演示供给证明无效，拒绝继续")
)

type demoRequest struct {
	V          int    `json:"v"`
	Op         string `json:"op"`
	Nonce      string `json:"nonce"`
	Instance   string `json:"instance"`
	Generation string `json:"generation"`
	App        string `json:"app"`
	Store      string `json:"store"`
	Pubsub     string `json:"pubsub"`
	Prefix     string `json:"prefix"`
	Workflow   string `json:"workflow"`
	HTTP       string `json:"http"`
	GRPC       string `json:"grpc"`
	Lease      string `json:"lease"`
	Seed       bool   `json:"seed"`
}

// canonicalDemoPrefix 把私有演示前缀统一规范为 "<name>/"。
// 这样 "offline163" 与 "offline163/" 无论在首启还是重启都绑定到同一组持久化键，
// 不会因为尾斜线变化导致既有事实不可见；空值、空白、前导斜线或双斜线一律拒绝。
func canonicalDemoPrefix(raw string) (string, bool) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return "", false
	}
	base := strings.TrimSuffix(raw, "/")
	if !demoName.MatchString(base) {
		return "", false
	}
	return base + "/", true
}

// 私库选择独立于 SEED_DEMO。错配时不能进入默认补种路径。
func privateDemoFromEnv() (*demoRequest, error) {
	mode, present := os.LookupEnv("I3_PRIVATE_DEMO")
	if !present || mode == "0" {
		if os.Getenv("I3_DEMO_INSTANCE") != "" || os.Getenv("I3_DEMO_GENERATION") != "" {
			return nil, errDemoProof
		}
		return nil, nil
	}
	// 专库拓扑使用 true/false，旧应用使用 1/0。线上协议始终发送布尔值。
	value := os.Getenv("SEED_DEMO")
	switch value {
	case "0", "1", "true", "false":
	default:
		return nil, errDemoProof
	}
	if mode != "1" {
		return nil, errors.New("I3_PRIVATE_DEMO 只接受 0 或 1")
	}
	prefix, ok := canonicalDemoPrefix(os.Getenv("LEDGER_PREFIX"))
	if !ok {
		return nil, errDemoProof
	}
	r := &demoRequest{V: 1, Instance: os.Getenv("I3_DEMO_INSTANCE"), Generation: os.Getenv("I3_DEMO_GENERATION"), App: os.Getenv("DAPR_APP_ID"),
		Store: env("STATE_STORE", "statestore"), Pubsub: env("PUBSUB", "pubsub"), Prefix: prefix, Workflow: os.Getenv("WORKFLOW_NAME"),
		HTTP: os.Getenv("DAPR_HTTP_ENDPOINT"), GRPC: os.Getenv("DAPR_GRPC_ENDPOINT"), Seed: value == "1" || value == "true"}
	for _, s := range []string{r.Instance, r.Generation, r.App, r.Store, r.Pubsub, r.Workflow} {
		if !demoName.MatchString(s) {
			return nil, errDemoProof
		}
	}
	u, err := url.Parse(r.HTTP)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() == "" || r.HTTP != "http://"+u.Host || os.Getenv("SKIP_PROBE") == "1" {
		return nil, errDemoProof
	}
	for _, addr := range []string{u.Host, r.GRPC} {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" || port == "" || strings.ContainsAny(host, "/ \\") {
			return nil, errDemoProof
		}
	}
	// 不允许环境代理代替专网端点。物理隔离和 sidecar 的实际挂载由供给方在每轮复核。
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		if os.Getenv(key) != "" {
			return nil, errDemoProof
		}
	}
	return r, nil
}

// 目录和 socket 均来自只读专卷。文件属主无法证明监听进程身份，还要检查内核对端。
func demoPeer(c *net.UnixConn, uid uint32) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return errDemoProof
	}
	// Linux SO_PEERCRED 和 Darwin LOCAL_PEERCRED 的第二个 uint32 都是有效 UID。
	// 单一源码同时用于 Linux 容器和 macOS 离线验证，其他 ABI 拒绝。
	var level, opt uintptr
	switch runtime.GOOS {
	case "linux":
		level, opt = 1, 17
	case "darwin":
		level, opt = 0, 1
	default:
		return errDemoProof
	}
	var cred [32]uint32
	size := uint32(unsafe.Sizeof(cred))
	var errno syscall.Errno
	err = raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, level, opt, uintptr(unsafe.Pointer(&cred[0])), uintptr(unsafe.Pointer(&size)), 0)
	})
	if err != nil || errno != 0 || size < 12 || cred[1] != uid {
		return errDemoProof
	}
	return nil
}

func dialDemo(ctx context.Context, path string, uid, gid uint32) (*net.UnixConn, error) {
	for name, mode := range map[string]os.FileMode{filepath.Dir(path): os.ModeDir | 0750, path: os.ModeSocket | 0660} {
		info, err := os.Lstat(name)
		if err != nil || info.Mode() != mode {
			return nil, errDemoProof
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != uid || st.Gid != gid {
			return nil, errDemoProof
		}
	}
	d := net.Dialer{Timeout: demoTimeout}
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errDemoProof
	}
	uc := c.(*net.UnixConn)
	if err := demoPeer(uc, uid); err != nil {
		uc.Close()
		return nil, err
	}
	return uc, nil
}

// 固定使用业务 Store 和 Durable Task 共用的连接，不能另造一条仅用于验证的路由。
// v1 没有在线接管或 release。异常断连后不重连、不重放，并同步关闭 Dapr 写闸门与在途写上下文。
type demoLease struct {
	ready        atomic.Bool
	writable     atomic.Bool
	pending      atomic.Bool
	port         int
	mu           sync.Mutex
	req          demoRequest
	log          *store.Store
	grpc         *grpc.ClientConn
	socket       *net.UnixConn
	replies      chan []byte
	ctx          context.Context
	cancel       context.CancelCauseFunc
	phase, proof string
	sealed       map[string]demoTip
}

func openDemo(ctx context.Context, r demoRequest, log *store.Store, conn *grpc.ClientConn, path string, uid, gid uint32) (*demoLease, error) {
	port := bff.PortOfAddr(env("ADDR", ":8080"))
	canonical, ok := canonicalDemoPrefix(r.Prefix)
	if !ok || r.Prefix != canonical || port <= 0 || port > 65535 || log == nil || conn == nil || log.Prefix() != canonical || log.StateStore() != r.Store || conn.Target() != r.GRPC {
		return nil, errDemoProof
	}
	c, err := dialDemo(ctx, path, uid, gid)
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancelCause(ctx)
	l := &demoLease{port: port, req: r, log: log, grpc: conn, socket: c, replies: make(chan []byte), ctx: life, cancel: cancel}
	// 在 Begin 之前即安装写闸门（默认关闭），确保未持证、禁种、只读重启和失证后都不会有任何写请求到达存储。
	log.Client().SetWriteGuard(l.guardWrite)
	context.AfterFunc(life, func() {
		l.ready.Store(false)
		l.writable.Store(false)
		c.Close()
		log.Client().CloseIdleConnections()
	})
	go l.readReplies()
	return l, nil
}

func (l *demoLease) revoke() {
	l.ready.Store(false)
	l.writable.Store(false)
	l.cancel(errDemoProof)
	l.log.Client().CloseIdleConnections()
}

// guardWrite 在 Dapr 写路径发出前校验租约状态，并将写请求上下文绑定到租约生命周期：
// 即使调用方传入 context.Background() 或 WithoutCancel，失证瞬间也会立刻中断在途写并拒绝后续写。
func (l *demoLease) guardWrite(ctx context.Context) (context.Context, func(), error) {
	if !l.writable.Load() || l.ctx.Err() != nil {
		return nil, nil, fmt.Errorf("%w：%w", dapr.ErrWriteBlocked, errDemoProof)
	}
	wctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(l.ctx, func() {
		cancel(fmt.Errorf("%w：%w", dapr.ErrWriteBlocked, errDemoProof))
	})
	if !l.writable.Load() || l.ctx.Err() != nil {
		stop()
		cancel(fmt.Errorf("%w：%w", dapr.ErrWriteBlocked, errDemoProof))
		return nil, nil, fmt.Errorf("%w：%w", dapr.ErrWriteBlocked, errDemoProof)
	}
	return wctx, func() {
		stop()
		cancel(nil)
	}, nil
}

func (l *demoLease) readReplies() {
	defer l.revoke()
	b := bufio.NewReaderSize(l.socket, 8192)
	for {
		line, err := b.ReadSlice('\n')
		if err != nil || !l.pending.CompareAndSwap(true, false) {
			return
		}
		select {
		case l.replies <- bytes.Clone(line):
		case <-l.ctx.Done():
			return
		}
	}
}

func (l *demoLease) Begin(ctx context.Context, s *store.Store) (seed.DemoStart, error) {
	phase, err := l.exchange(ctx, s, "begin")
	if err != nil {
		return 0, err
	}
	// 仅在启种首启阶段打开写闸门；禁种首启和只读重启在校验完成并放行入口前始终保持禁写。
	if phase == "fresh" && l.req.Seed {
		l.writable.Store(true)
		if l.ctx.Err() != nil {
			l.revoke()
			return 0, errDemoProof
		}
	}
	// 真实构建可能持续几分钟，初始化期间也要续约。
	go func() {
		ticker := time.NewTicker(demoHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-l.ctx.Done():
				return
			case <-ticker.C:
				if l.Check(l.ctx, s) != nil {
					return
				}
			}
		}
	}()
	if phase == "restart" {
		return seed.DemoRestart, nil
	}
	return seed.DemoFresh, nil
}

func (l *demoLease) Check(ctx context.Context, s *store.Store) error {
	_, err := l.exchange(ctx, s, "check")
	return err
}

func (l *demoLease) Complete(ctx context.Context, s *store.Store, enabled bool) error {
	if enabled != l.req.Seed {
		l.revoke()
		return errDemoProof
	}
	_, err := l.exchange(ctx, s, "complete")
	return err
}

// 每轮串行执行直到两次读回都完成。任何不确定结果永久关闭本连接。
func (l *demoLease) exchange(parent context.Context, s *store.Store, op string) (phase string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer func() {
		if err != nil {
			l.revoke()
		}
	}()
	if s != l.log || l.ctx.Err() != nil || parent.Err() != nil || (op == "begin") != (l.phase == "") || op == "complete" && l.phase != "fresh" {
		return "", errDemoProof
	}
	ctx, cancel := context.WithTimeout(parent, demoTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if l.socket.SetWriteDeadline(deadline) != nil {
		return "", errDemoProof
	}
	var challenge [32]byte
	rand.Read(challenge[:])
	r := l.req
	r.Op, r.Nonce = op, hex.EncodeToString(challenge[:])
	if !l.pending.CompareAndSwap(false, true) || json.NewEncoder(l.socket).Encode(r) != nil {
		return "", errDemoProof
	}
	var raw []byte
	select {
	case raw = <-l.replies:
	case <-ctx.Done():
		return "", errDemoProof
	case <-l.ctx.Done():
		return "", errDemoProof
	}
	a, err := demoResponse(raw)
	if err != nil || a["v"] != "1" || a["nonce"] != r.Nonce || a["op"] != op || !demoToken.MatchString(a["lease"]) || !demoToken.MatchString(a["proof"]) ||
		a["lease"] == r.Nonce || a["proof"] == r.Nonce || a["proof"] == a["lease"] || a["proof"] == l.proof || r.Lease != "" && r.Lease != a["lease"] {
		return "", errDemoProof
	}
	phase = a["phase"]
	if op == "begin" && phase != "fresh" && phase != "restart" || op == "check" && phase != l.phase || op == "complete" && phase != "ready" {
		return "", errDemoProof
	}
	if op == "begin" && phase == "restart" {
		sealed := make(map[string]demoTip, len(seed.PrivateDemoLedgers))
		for _, name := range seed.PrivateDemoLedgers {
			sealed[name] = demoTip{a[name+"Seq"], a[name+"Head"]}
		}
		l.sealed = sealed
	}
	if !l.routesMatch(ctx, a["proof"]) || ctx.Err() != nil || l.ctx.Err() != nil {
		return "", errDemoProof
	}
	l.req.Lease, l.phase, l.proof = a["lease"], phase, a["proof"]
	return phase, nil
}

// 只有重启的首帧可携带全部受保护账本的封存值。后续续约不能替换首帧证据。
type demoTip struct{ seq, head string }

func demoResponse(raw []byte) (map[string]string, error) {
	names := []string{"v", "op", "nonce", "lease", "phase", "proof"}
	var frame struct{ Op, Phase string }
	if json.Unmarshal(raw, &frame) != nil {
		return nil, errDemoProof
	}
	restart := frame.Op == "begin" && frame.Phase == "restart"
	if restart {
		for _, name := range seed.PrivateDemoLedgers {
			names = append(names, name+"Seq", name+"Head")
		}
	}
	fields, err := demoFields(raw, names...)
	if err != nil {
		return nil, err
	}
	if restart {
		for _, name := range seed.PrivateDemoLedgers {
			seq, head := fields[name+"Seq"], fields[name+"Head"]
			n, err := strconv.Atoi(seq)
			if err != nil || n < 0 || strconv.Itoa(n) != seq {
				return nil, errDemoProof
			}
			if n == 0 {
				if head != "empty" {
					return nil, errDemoProof
				}
			} else if !strings.HasPrefix(head, "sha256:") || !demoToken.MatchString(strings.TrimPrefix(head, "sha256:")) {
				return nil, errDemoProof
			}
		}
	}
	return fields, nil
}

// 比对刚通过 Store.Load 全链校验的全部受保护账本末条身份（units/projects/agents/releases/fee/qa/dun/dunx），
// 防止 Agent 账本缺失、单本回退或双端分叉在冷重启时被静默放行。
func (l *demoLease) VerifyRestart(ledgers map[string][]store.Fact) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx.Err() != nil || l.phase != "restart" || len(l.sealed) != len(seed.PrivateDemoLedgers) {
		l.revoke()
		return errDemoProof
	}
	for _, name := range seed.PrivateDemoLedgers {
		facts, ok := ledgers[name]
		if !ok {
			l.revoke()
			return errDemoProof
		}
		tip := demoTip{"0", "empty"}
		if len(facts) > 0 {
			last := facts[len(facts)-1]
			tip = demoTip{strconv.Itoa(last.Seq), last.Hash}
		}
		if tip != l.sealed[name] {
			l.revoke()
			return errDemoProof
		}
	}
	return nil
}

// 不接受重复字段、未知字段、大小写别名、尾随对象或字符串版本号。
func demoFields(data []byte, names ...string) (map[string]string, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, errDemoProof
	}
	out := make(map[string]string, len(names))
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, errDemoProof
		}
		k, ok := key.(string)
		if _, exists := out[k]; !ok || exists {
			return nil, errDemoProof
		}
		v, err := d.Token()
		if err != nil {
			return nil, errDemoProof
		}
		if k == "v" && v == json.Number("1") {
			out[k] = "1"
			continue
		}
		str, ok := v.(string)
		if !ok || k == "v" {
			return nil, errDemoProof
		}
		out[k] = str
	}
	if t, err = d.Token(); err != nil || t != json.Delim('}') || len(out) != len(names) {
		return nil, errDemoProof
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errDemoProof
	}
	for _, k := range names {
		if _, ok := out[k]; !ok {
			return nil, errDemoProof
		}
	}
	return out, nil
}

// Dapr runtime v1 的 GetStateRequest 只需 store_name(1) 和 key(2)。
// 通过 grpc-go 的 MessageV1 兼容层使用同一条连接，响应只读字段 1，忽略其余元数据。
type demoStateKey struct {
	Store string `protobuf:"bytes,1,opt,name=store_name,proto3"`
	Key   string `protobuf:"bytes,2,opt,name=key,proto3"`
}

func (k *demoStateKey) Reset()       { *k = demoStateKey{} }
func (*demoStateKey) String() string { return "GetState" }
func (*demoStateKey) ProtoMessage()  {}

func (l *demoLease) routesMatch(ctx context.Context, proof string) bool {
	dc := l.log.Client()
	meta, err := dc.AppConnection(ctx)
	if err != nil || meta.AppID != l.req.App || meta.Port != l.port {
		return false
	}
	var id wrapperspb.StringValue
	if l.grpc.Invoke(ctx, demoAPI+"GetMetadata", &emptypb.Empty{}, &id) != nil || id.Value != l.req.App {
		return false
	}
	data, _, err := dc.GetState(ctx, l.req.Store, demoMarker)
	if err != nil {
		return false
	}
	var response wrapperspb.BytesValue
	if l.grpc.Invoke(ctx, demoAPI+"GetState", &demoStateKey{Store: l.req.Store, Key: demoMarker}, &response) != nil {
		return false
	}
	for _, raw := range [][]byte{data, response.Value} {
		if len(raw) > 512 {
			return false
		}
		m, err := demoFields(raw, "proof")
		if err != nil || m["proof"] != proof {
			return false
		}
	}
	return true
}

// 初始化与运行期共用同一个租约，入口与写权只在最后一次双读成功后统一打开。
func (l *demoLease) initialize(opts seed.Options) error {
	if err := seed.RunPrivateDemo(l.ctx, l.log, opts, l, l.req.Seed); err != nil {
		l.revoke()
		return err
	}
	if err := l.Check(l.ctx, l.log); err != nil {
		return err
	}
	if l.ctx.Err() != nil {
		l.revoke()
		return errDemoProof
	}
	l.writable.Store(true)
	l.ready.Store(true)
	if l.ctx.Err() != nil {
		l.revoke()
		return errDemoProof
	}
	return nil
}

func (l *demoLease) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.ready.Load() || l.ctx.Err() != nil {
			http.Error(w, "私有实例已停止", http.StatusServiceUnavailable)
			return
		}
		// 将请求上下文直接绑定到租约生命周期：即使调用方未配置 BaseContext，失证瞬间也会取消在途处理器。
		reqCtx, cancel := context.WithCancelCause(r.Context())
		stop := context.AfterFunc(l.ctx, func() { cancel(errDemoProof) })
		defer func() {
			stop()
			cancel(nil)
		}()
		if !l.ready.Load() || l.ctx.Err() != nil {
			http.Error(w, "私有实例已停止", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r.WithContext(reqCtx))
	})
}
