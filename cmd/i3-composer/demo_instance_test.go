package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/bff"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestPrivateDemoRejectsBeforeContact(t *testing.T) {
	t.Setenv("I3_DEMO_INSTANCE", "")
	t.Setenv("I3_DEMO_GENERATION", "")
	var requests atomic.Int32
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
	defer sidecar.Close()
	t.Setenv("DAPR_HTTP_ENDPOINT", sidecar.URL)
	t.Setenv("LEDGER_PREFIX", "private/")
	t.Setenv("SKIP_PROBE", "1")
	t.Setenv("ADDR", "invalid")
	for _, mode := range []string{"1", "", "true", " 1"} {
		t.Setenv("I3_PRIVATE_DEMO", mode)
		for _, enabled := range []string{"0", "1"} {
			t.Setenv("SEED_DEMO", enabled)
			err := run()
			if err == nil || !(strings.Contains(err.Error(), "供给证明") || strings.Contains(err.Error(), "I3_PRIVATE_DEMO")) {
				t.Fatalf("mode=%q seed=%s: %v", mode, enabled, err)
			}
		}
	}
	if requests.Load() != 0 {
		t.Fatal("拒绝之前不应访问状态组件")
	}
	t.Setenv("I3_PRIVATE_DEMO", "0")
	if lease, err := privateDemoFromEnv(); lease != nil || err != nil {
		t.Fatal("显式关闭应保留原路径")
	}
}

// 协议端独立持有状态，只在测试进程中监听本机临时路径和回环端口。
type demoFixture struct {
	cfg                             demoRequest
	path                            string
	grpc                            *grpc.ClientConn
	log                             *store.Store
	mu                              sync.Mutex
	active                          net.Conn
	phase, fault, marker, proofPath string
	writes, renewals, completions   int
	data                            map[string]json.RawMessage
	tags                            map[string]int
	watermark                       *demoWatermark
	version                         int
	refused                         bool
	beforeWrite                     func(context.Context) bool
}

func newDemoFixture(t *testing.T) *demoFixture {
	t.Helper()
	f := &demoFixture{data: map[string]json.RawMessage{}, tags: map[string]int{}}
	httpSidecar := httptest.NewServer(http.HandlerFunc(f.serveState))
	t.Cleanup(httpSidecar.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rpc := grpc.NewServer(grpc.UnknownServiceHandler(f.serveGRPC))
	go rpc.Serve(ln)
	t.Cleanup(rpc.Stop)
	for k, v := range map[string]string{
		"I3_PRIVATE_DEMO": "1", "I3_DEMO_INSTANCE": "demo1", "I3_DEMO_GENERATION": "vol1", "DAPR_APP_ID": "demo1", "LEDGER_PREFIX": "demo1/", "WORKFLOW_NAME": "demo1",
		"ADDR": ":8080", "STATE_STORE": "statestore", "PUBSUB": "pubsub", "SKIP_PROBE": "0", "SEED_DEMO": "1", "DAPR_HTTP_ENDPOINT": httpSidecar.URL, "DAPR_GRPC_ENDPOINT": ln.Addr().String(),
		"HTTP_PROXY": "", "HTTPS_PROXY": "", "http_proxy": "", "https_proxy": "",
	} {
		t.Setenv(k, v)
	}
	cfg, err := privateDemoFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	f.cfg = *cfg
	f.grpc, err = grpc.NewClient(cfg.GRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.grpc.Close() })
	f.log = store.New(dapr.New(cfg.HTTP), cfg.Store, cfg.Prefix)
	// macOS 的 TMPDIR 可能长于 sockaddr_un。
	dir, err := os.MkdirTemp("/tmp", "i3-demo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(dir) })
	if err = os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	f.path = filepath.Join(dir, "lease.sock")
	sock, err := net.ListenUnix("unix", &net.UnixAddr{Name: f.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sock.Close() })
	if err = os.Chmod(f.path, 0660); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := sock.AcceptUnix()
			if err != nil {
				return
			}
			go f.provide(c)
		}
	}()
	return f
}

func (f *demoFixture) open(t *testing.T) *demoLease {
	t.Helper()
	return f.openWith(t, f.cfg)
}

func (f *demoFixture) openWith(t *testing.T, cfg demoRequest) *demoLease {
	t.Helper()
	info, err := os.Lstat(f.path)
	if err != nil {
		t.Fatal(err)
	}
	// 每个模拟进程使用独立的 dapr.Client 与 Store，避免并发进程共享写闸门或读缓存。
	procLog := store.New(dapr.New(cfg.HTTP), cfg.Store, cfg.Prefix)
	l, err := openDemo(t.Context(), cfg, procLog, f.grpc, f.path, uint32(os.Geteuid()), info.Sys().(*syscall.Stat_t).Gid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.cancel(context.Canceled) })
	return l
}
func (f *demoFixture) provide(c *net.UnixConn) {
	defer c.Close()
	if demoPeer(c, uint32(os.Geteuid())) != nil {
		return
	}
	dec := json.NewDecoder(c)
	var token [32]byte
	rand.Read(token[:])
	lease := hex.EncodeToString(token[:])
	seen := map[string]bool{}
	for {
		var frame struct {
			demoRequest
			Seed *bool `json:"seed"`
		}
		if dec.Decode(&frame) != nil || frame.Seed == nil {
			return
		}
		f.mu.Lock()
		r := frame.demoRequest
		r.Seed = *frame.Seed
		cfg := r
		cfg.Op, cfg.Nonce, cfg.Lease = "", "", ""
		expected := f.cfg
		// 严格比对规范化后的完整前缀，不允许鉴权口径与实际持久化键前缀分歧。
		if cfg != expected || !demoToken.MatchString(r.Nonce) || seen[r.Nonce] {
			f.mu.Unlock()
			return
		}
		seen[r.Nonce] = true
		switch r.Op {
		case "begin":
			if f.active != nil || r.Lease != "" || f.fault == "volume" || f.phase == "frozen" {
				f.mu.Unlock()
				return
			}
			if f.phase == "ready" {
				got := f.snapshot()
				if got == nil || f.watermark == nil || !reflect.DeepEqual(*got, *f.watermark) {
					f.phase = "frozen"
					f.refused = true
					f.mu.Unlock()
					return
				}
			}
			f.active = c
			if f.phase == "ready" {
				f.phase = "restart"
			} else {
				f.phase = "fresh"
			}
		case "check":
			if f.active != c || r.Lease != lease {
				f.mu.Unlock()
				return
			}
			f.renewals++
		case "complete":
			if f.active != c || r.Lease != lease || f.phase != "fresh" {
				f.mu.Unlock()
				return
			}
			if f.fault == "lost-complete" {
				f.phase = "frozen"
				f.mu.Unlock()
				return
			}
			f.completions++
			f.phase = "ready"
		default:
			f.mu.Unlock()
			return
		}
		var random [32]byte
		rand.Read(random[:])
		f.marker = hex.EncodeToString(random[:])
		out := map[string]any{"v": 1, "op": r.Op, "lease": lease, "phase": f.phase, "nonce": r.Nonce, "proof": f.marker}
		if r.Op == "begin" && f.phase == "restart" {
			for _, name := range seed.PrivateDemoLedgers {
				tip := f.watermark.Heads[name]
				out[name+"Seq"] = tip.seq
				out[name+"Head"] = tip.head
			}
			switch f.fault {
			case "missing-tip":
				delete(out, "projectsSeq")
			case "missing-agents":
				delete(out, "agentsSeq")
			case "wrong-units":
				out["unitsHead"] = "sha256:" + strings.Repeat("0", 64)
			case "wrong-projects":
				out["projectsHead"] = "sha256:" + strings.Repeat("0", 64)
			case "wrong-agents":
				out["agentsHead"] = "sha256:" + strings.Repeat("0", 64)
			case "wrong-fee":
				out["feeHead"] = "sha256:" + strings.Repeat("0", 64)
			case "bad-seq":
				out["unitsSeq"] = "01"
			case "wrong-count":
				out["projectsSeq"] = "42"
			}
		}
		switch f.fault {
		case "duplicate":
			f.mu.Unlock()
			c.Write([]byte("{\"v\":1,\"v\":1}\n"))
			return
		case "nonce":
			out["nonce"] = "bad"
		case "phase":
			out["phase"] = "ready"
		case "lease":
			if r.Op == "check" {
				out["lease"] = strings.Repeat("b", 64)
			}
		case "stall":
			f.mu.Unlock()
			_, _ = io.Copy(io.Discard, c)
			return
		}
		f.mu.Unlock()
		if json.NewEncoder(c).Encode(out) != nil {
			return
		}
	}
}

func (f *demoFixture) currentProof() string {
	if f.proofPath == "" {
		return f.marker
	}
	b, _ := os.ReadFile(f.proofPath)
	return string(b)
}

func (f *demoFixture) serveState(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/v1.0/metadata" {
		id := "demo1"
		if f.fault == "http-app" {
			id = "wrong"
		}
		port := 8080
		if f.fault == "port" {
			port = 8081
		}
		json.NewEncoder(w).Encode(map[string]any{"id": id, "appConnectionProperties": map[string]int{"port": port}})
		return
	}
	const base = "/v1.0/state/statestore"
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, base+"/") {
		k := strings.TrimPrefix(r.URL.Path, base+"/")
		if k == demoMarker {
			value := f.currentProof()
			if f.fault == "http" {
				value = "wrong"
			}
			json.NewEncoder(w).Encode(map[string]string{"proof": value})
			return
		}
		if raw, ok := f.data[k]; ok {
			w.Header().Set("ETag", strconv.Itoa(f.tags[k]))
			w.Write(raw)
			return
		}
		w.WriteHeader(204)
		return
	}
	if r.Method == "POST" && r.URL.Path == base {
		hook := f.beforeWrite
		if hook != nil {
			f.mu.Unlock()
			ok := hook(r.Context())
			f.mu.Lock()
			if !ok || r.Context().Err() != nil {
				return
			}
		}
		var items []struct {
			Key, ETag string
			Value     json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&items) != nil {
			w.WriteHeader(400)
			return
		}
		for _, it := range items {
			if it.ETag != "" && it.ETag != strconv.Itoa(f.tags[it.Key]) {
				w.WriteHeader(409)
				return
			}
			f.tags[it.Key]++
			f.data[it.Key] = it.Value
			f.writes++
		}
		w.WriteHeader(204)
		return
	}
	w.WriteHeader(404)
}

func (f *demoFixture) serveGRPC(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "/dapr.proto.runtime.v1.Dapr/GetMetadata":
		if err := stream.RecvMsg(&emptypb.Empty{}); err != nil {
			return err
		}
		id := "demo1"
		if f.fault == "grpc-app" {
			id = "wrong"
		}
		return stream.SendMsg(wrapperspb.String(id))
	case "/dapr.proto.runtime.v1.Dapr/GetState":
		var k demoStateKey
		if err := stream.RecvMsg(&k); err != nil {
			return err
		}
		if k.Key != "i3-demo-proof-v1" || k.Store != "statestore" {
			return errors.New("key")
		}
		proof := f.currentProof()
		if f.fault == "grpc" || f.fault == "complete-grpc" && f.phase == "ready" {
			proof = "wrong"
		}
		b, _ := json.Marshal(map[string]string{"proof": proof})
		return stream.SendMsg(wrapperspb.Bytes(b))
	}
	return errors.New("unexpected RPC")
}

// 测试端的库外证据单独保存。调用方明确模拟正常封写排空，EOF 本身不能提供这份证据。
type demoWatermark struct {
	Generation string
	Version    int
	Seed       bool
	Chains     map[string][32]byte
	Heads      map[string]demoTip
}

func (f *demoFixture) ledgerBase(name string) string {
	if name == store.UnitsLog || name == "releases" {
		return "log:" + name + ":"
	}
	return f.cfg.Prefix + "log:" + name + ":"
}

// 在测试端锁下从头逐条回溯全部受保护账本，不依赖应用投影或缓存。摘要包含头和有序正文。
func (f *demoFixture) snapshot() *demoWatermark {
	mark := &demoWatermark{
		Generation: f.cfg.Generation,
		Version:    f.version,
		Seed:       f.cfg.Seed,
		Chains:     make(map[string][32]byte, len(seed.PrivateDemoLedgers)),
		Heads:      make(map[string]demoTip, len(seed.PrivateDemoLedgers)),
	}
	for _, name := range seed.PrivateDemoLedgers {
		base := f.ledgerBase(name)
		raw, ok := f.data[base+"head"]
		if !ok {
			if !f.cfg.Seed || name == "releases" {
				mark.Heads[name] = demoTip{"0", "empty"}
				mark.Chains[name] = sha256.Sum256([]byte("confirmed-empty:" + name))
				continue
			}
			return nil
		}
		var head struct {
			Seq  int
			Hash string
		}
		if json.Unmarshal(raw, &head) != nil || head.Seq < 0 {
			return nil
		}
		if head.Seq == 0 {
			if f.cfg.Seed && name != "releases" {
				return nil
			}
			mark.Heads[name] = demoTip{"0", "empty"}
			mark.Chains[name] = sha256.Sum256([]byte("confirmed-empty:" + name))
			continue
		}
		mark.Heads[name] = demoTip{strconv.Itoa(head.Seq), head.Hash}
		digest := sha256.New()
		fmt.Fprintf(digest, "%d:%s", len(raw), raw)
		for seq, hash := head.Seq, head.Hash; seq > 0; seq-- {
			short := strings.TrimPrefix(hash, "sha256:")
			if len(short) != 64 {
				return nil
			}
			body := f.data[fmt.Sprintf("%s%08d:%s", base, seq, short[:16])]
			var fact store.Fact
			if json.Unmarshal(body, &fact) != nil || fact.Seq != seq || fact.Hash != hash || seq == 1 && fact.Prev != "" {
				return nil
			}
			fmt.Fprintf(digest, "%d:%s", len(body), body)
			hash = fact.Prev
		}
		var sum [32]byte
		copy(sum[:], digest.Sum(nil))
		mark.Chains[name] = sum
	}
	return mark
}

func (f *demoFixture) disconnect(clean bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active != nil {
		f.active.Close()
		f.active = nil
	}
	if clean && (f.phase == "ready" || f.phase == "restart") {
		f.version++
		f.watermark = f.snapshot()
		f.phase = "ready"
	} else {
		f.phase = "frozen"
	}
}

func TestPrivateDemoConfig(t *testing.T) {
	newDemoFixture(t)
	for value, want := range map[string]bool{"0": false, "1": true, "false": false, "true": true} {
		t.Setenv("SEED_DEMO", value)
		cfg, err := privateDemoFromEnv()
		if err != nil || cfg.Seed != want {
			t.Fatalf("SEED_DEMO=%s", value)
		}
	}
	for k, v := range map[string]string{"I3_PRIVATE_DEMO": "0", "SEED_DEMO": "yes", "WORKFLOW_NAME": "", "LEDGER_PREFIX": "demo1//", "HTTP_PROXY": "invalid", "SKIP_PROBE": "1", "DAPR_GRPC_ENDPOINT": "http://bad:8000"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := privateDemoFromEnv(); err == nil {
				t.Fatal("配置错误时不得回退")
			}
		})
	}
}

func TestPrivateDemoProtocol(t *testing.T) {
	f := newDemoFixture(t)
	l := f.open(t)
	if err := l.initialize(seed.Options{}); err != nil {
		t.Fatal(err)
	}
	facts, err := f.log.Shared().Load(t.Context(), "units")
	if err != nil || len(facts) != 7 {
		t.Fatalf("登记数 %d: %v", len(facts), err)
	}
	if err := f.open(t).initialize(seed.Options{}); err == nil {
		t.Fatal("并发写者获准")
	}
	f.disconnect(true)
	select {
	case <-l.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("断连未封入口")
	}
	l2 := f.open(t)
	if err := l2.initialize(seed.Options{}); err != nil {
		t.Fatal(err)
	}
	after, err := f.log.Shared().Load(t.Context(), "units")
	if err != nil || !reflect.DeepEqual(facts, after) {
		t.Fatal("重启改变登记")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.completions != 1 || f.phase != "restart" {
		t.Fatal("不应再次 complete")
	}
}

func (f *demoFixture) inject(fault string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fault = fault
}
func (f *demoFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}
func gateStatus(l *demoLease) int {
	w := httptest.NewRecorder()
	l.gate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })).ServeHTTP(w, httptest.NewRequest("POST", "/callback", nil))
	return w.Code
}
func TestPrivateDemoRefuse(t *testing.T) {
	for _, fault := range []string{"http", "grpc", "http-app", "grpc-app", "port", "volume", "duplicate", "nonce", "phase", "lease", "stall", "generation", "seed"} {
		t.Run(fault, func(t *testing.T) {
			f := newDemoFixture(t)
			f.inject(fault)
			l := f.open(t)
			switch fault {
			case "generation":
				l.req.Generation = "vol2"
			case "seed":
				l.req.Seed = false
			}
			if gateStatus(l) != 503 || l.initialize(seed.Options{}) == nil || gateStatus(l) != 503 || f.count() != 0 {
				t.Fatal("无有效双读仍放行或写入")
			}
		})
	}
}
func TestPrivateDemoSocket(t *testing.T) {
	f := newDemoFixture(t)
	l := f.open(t)
	if demoPeer(l.socket, uint32(os.Geteuid()+1)) == nil {
		t.Fatal("未识别对端 UID")
	}
	if err := os.Chmod(f.path, 0666); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dialDemo(t.Context(), f.path, uint32(os.Geteuid()), info.Sys().(*syscall.Stat_t).Gid); err == nil {
		t.Fatal("允许非专属组访问")
	}
}
func TestPrivateDemoLoss(t *testing.T) {
	for _, fault := range []string{"lost-complete", "complete-grpc", "EOF", "grpc", "http", "lease", "interrupted"} {
		t.Run(fault, func(t *testing.T) {
			f := newDemoFixture(t)
			l := f.open(t)
			opts := seed.Options{}
			if fault == "lost-complete" || fault == "complete-grpc" {
				f.inject(fault)
			}
			if fault == "interrupted" {
				opts.Test = func(ctx context.Context, _, _ string, _ domain.UnitKind, _ map[string]string) (int, int, []string, error) {
					f.disconnect(false)
					select {
					case <-ctx.Done():
						return 0, 0, nil, ctx.Err()
					case <-time.After(time.Second):
						t.Fatal("断线未中断初始化")
						return 0, 0, nil, nil
					}
				}
			}
			err := l.initialize(opts)
			if fault == "lost-complete" || fault == "complete-grpc" || fault == "interrupted" {
				if err == nil {
					t.Fatal("中断或回执不明仍放行")
				}
			} else {
				if err != nil || gateStatus(l) != 200 {
					t.Fatalf("未正常开放 %v", err)
				}
				if fault == "EOF" {
					f.disconnect(false)
				} else {
					f.inject(fault)
					if l.Check(l.ctx, l.log) == nil {
						t.Fatal("续约未拒绝")
					}
				}
			}
			select {
			case <-l.ctx.Done():
			case <-time.After(time.Second):
				t.Fatal("失证未停服")
			}
			if gateStatus(l) != 503 {
				t.Fatal("失证未封入口")
			}
			n := f.count()
			if f.open(t).initialize(seed.Options{}) == nil || f.count() != n {
				t.Fatal("异常后自动重播")
			}
		})
	}
}
func TestPrivateDemoSlowInit(t *testing.T) {
	f := newDemoFixture(t)
	l := f.open(t)
	var once sync.Once
	err := l.initialize(seed.Options{Test: func(ctx context.Context, _, _ string, _ domain.UnitKind, _ map[string]string) (int, int, []string, error) {
		once.Do(func() {
			f.mu.Lock()
			n := f.renewals
			f.mu.Unlock()
			timeout := time.After(8 * time.Second)
			for {
				select {
				case <-timeout:
					t.Fatal("慢初始化无续约")
				case <-ctx.Done():
					t.Fatal("初始化失证")
				case <-time.After(50 * time.Millisecond):
				}
				f.mu.Lock()
				renewed := f.renewals > n && f.phase == "fresh" && f.completions == 0
				f.mu.Unlock()
				if renewed {
					if gateStatus(l) != 503 {
						t.Fatal("初始化期间提前开放")
					}
					return
				}
			}
		})
		return 0, 0, nil, nil
	}})
	if err != nil || gateStatus(l) != 200 {
		t.Fatalf("慢初始化失败 %v", err)
	}
}

func TestPrivateDemoWatermark(t *testing.T) {
	for _, mode := range []string{"clean", "rollback", "same-seq", "missing", "projects", "body", "version", "disabled", "disabled-missing", "seed-drift"} {
		t.Run(mode, func(t *testing.T) {
			f := newDemoFixture(t)
			disabled := strings.HasPrefix(mode, "disabled") || mode == "seed-drift"
			f.cfg.Seed = !disabled
			l := f.open(t)
			if err := l.initialize(seed.Options{}); err != nil {
				t.Fatal(err)
			}
			const key = "log:units:head"
			f.mu.Lock()
			old := bytes.Clone(f.data[key])
			f.mu.Unlock()
			appendChanges := func(text string) {
				reg := f.log.Shared()
				if _, err := reg.Append(t.Context(), "units", store.FactUnitRemoved, "PA", map[string]any{"id": "fee", "createdSeq": 1}); err != nil {
					t.Fatal(err)
				}
				if fact, err := reg.Append(t.Context(), "units", store.FactBRDSaved, "PA", map[string]string{"proj": "p1", "v": "v1.3", "text": text}); err != nil || fact.Seq != 9 {
					t.Fatal("未得到合法第九条", err)
				}
			}
			if !disabled {
				appendChanges("manual")
			}
			f.disconnect(true)
			f.mu.Lock()
			if f.watermark == nil {
				f.mu.Unlock()
				t.Fatal("封存证据缺失")
			}
			switch mode {
			case "rollback", "same-seq":
				f.data[key] = old
			case "missing", "disabled-missing":
				f.watermark = nil
			case "projects":
				delete(f.data, "demo1/log:projects:head")
			case "body":
				for k := range f.data {
					if strings.HasPrefix(k, "log:units:00000007:") {
						delete(f.data, k)
					}
				}
			case "version":
				f.watermark.Version--
			}
			f.mu.Unlock()
			if mode == "same-seq" {
				appendChanges("alternate")
			}
			n := f.count()
			if disabled && n != 0 {
				t.Fatal("禁种仍有写入")
			}
			next := f.open(t)
			if mode == "seed-drift" {
				next.req.Seed = true
			}
			err := next.initialize(seed.Options{})
			if f.count() != n {
				t.Fatal("重启发生写入")
			}
			if mode == "clean" || mode == "disabled" {
				if err != nil {
					t.Fatal(err)
				}
				if !disabled {
					reg, err := f.log.Shared().Load(t.Context(), "units")
					v, e := store.ProjectUnits(reg)
					b, be := store.ProjectBRD(reg, "p1")
					if err != nil || e != nil || be != nil || len(v.Units) != 3 || b.Text != "manual" {
						t.Fatal("合法变更丢失")
					}
				}
				return
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if err == nil || gateStatus(next) != 503 || (mode != "seed-drift" && !f.refused) {
				t.Fatal("供给端未在 begin 拒绝")
			}
		})
	}
}

// TestPrivateDemoPrefixTrailingSlashNormalization 覆盖阻断项 #3：
// offline163 与 offline163/ 在首启与冷重启间任意切换都规范化为同一持久化前缀 "offline163/"，
// 原有种子与业务事实完全可见；不同前缀或非法前缀仍严格拒绝。
func TestPrivateDemoPrefixTrailingSlashNormalization(t *testing.T) {
	for _, tc := range []struct {
		name      string
		firstEnv  string
		secondEnv string
	}{
		{"无斜线首启后加斜线重启", "offline163", "offline163/"},
		{"有斜线首启后去斜线重启", "offline163/", "offline163"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDemoFixture(t)
			t.Setenv("LEDGER_PREFIX", tc.firstEnv)
			cfg1, err := privateDemoFromEnv()
			if err != nil {
				t.Fatalf("首启前缀解析失败：%v", err)
			}
			if cfg1.Prefix != "offline163/" {
				t.Fatalf("期望规范化前缀 offline163/，实际 %q", cfg1.Prefix)
			}
			f.cfg = *cfg1
			l1 := f.openWith(t, *cfg1)
			if err := l1.initialize(seed.Options{}); err != nil {
				t.Fatalf("首启失败：%v", err)
			}
			if _, err := l1.log.Append(t.Context(), "fee", store.FactItemNote, "BA", store.ItemNote{ID: "US-01", Text: "跨斜线持久化验证"}); err != nil {
				t.Fatalf("首启后业务写失败：%v", err)
			}
			f.disconnect(true)

			t.Setenv("LEDGER_PREFIX", tc.secondEnv)
			cfg2, err := privateDemoFromEnv()
			if err != nil {
				t.Fatalf("重启前缀解析失败：%v", err)
			}
			if cfg2.Prefix != "offline163/" {
				t.Fatalf("重启规范化前缀不符：%q", cfg2.Prefix)
			}
			l2 := f.openWith(t, *cfg2)
			if err := l2.initialize(seed.Options{}); err != nil {
				t.Fatalf("尾斜线变化后冷重启失败：%v", err)
			}
			feeFacts, err := l2.log.Load(t.Context(), "fee")
			if err != nil {
				t.Fatalf("重启读回 fee 失败：%v", err)
			}
			foundNote := false
			for _, fact := range feeFacts {
				if fact.Type == store.FactItemNote && bytes.Contains(fact.Payload, []byte("跨斜线持久化验证")) {
					foundNote = true
				}
			}
			if !foundNote {
				t.Fatal("尾斜线变化后原有业务事实不可见")
			}
			// 换用不同前缀或非法前缀必须拒绝。
			f.disconnect(true)
			t.Setenv("LEDGER_PREFIX", "other163/")
			otherCfg, err := privateDemoFromEnv()
			if err != nil {
				t.Fatal(err)
			}
			if err := f.openWith(t, *otherCfg).initialize(seed.Options{}); err == nil {
				t.Fatal("不同前缀不应获准接入")
			}
			for _, bad := range []string{"", "/", "/offline163", "offline163//", " offline163", "offline163/ "} {
				t.Setenv("LEDGER_PREFIX", bad)
				if _, err := privateDemoFromEnv(); err == nil {
					t.Fatalf("非法前缀 %q 未被拒绝", bad)
				}
			}
		})
	}
}

// TestPrivateDemoColdRestartAgentsAndFeeRollback 覆盖阻断项 #2：
// 冷重启时 Agent 账本缺失/截断或 fee/dun/releases 回退必须被拒绝，正常冷重启完整保留 9 名 Agent 与全部业务事实。
func TestPrivateDemoColdRestartAgentsAndFeeRollback(t *testing.T) {
	for _, mode := range []string{"clean", "agents-missing", "agents-truncated", "fee-rollback-seed", "fee-rollback-postseed", "dun-tag-rollback"} {
		t.Run(mode, func(t *testing.T) {
			f := newDemoFixture(t)
			l := f.open(t)
			if err := l.initialize(seed.Options{}); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			feeSeedHead := bytes.Clone(f.data[f.cfg.Prefix+"log:fee:head"])
			f.mu.Unlock()
			if _, err := l.log.Append(t.Context(), "fee", store.FactItemNote, "BA", store.ItemNote{ID: "US-01", Text: "重启前新增"}); err != nil {
				t.Fatal(err)
			}
			f.disconnect(true)

			readStore := store.New(dapr.New(f.cfg.HTTP), f.cfg.Store, f.cfg.Prefix)
			switch mode {
			case "agents-missing":
				f.mu.Lock()
				delete(f.data, f.cfg.Prefix+"log:agents:head")
				f.mu.Unlock()
			case "agents-truncated":
				facts, err := readStore.Load(t.Context(), "agents")
				if err != nil || len(facts) < 4 {
					t.Fatalf("加载 agents 失败：%v %d", err, len(facts))
				}
				raw, _ := json.Marshal(map[string]any{"seq": 2, "hash": facts[1].Hash})
				f.mu.Lock()
				f.data[f.cfg.Prefix+"log:agents:head"] = raw
				f.mu.Unlock()
			case "fee-rollback-seed":
				facts, err := readStore.Load(t.Context(), "fee")
				if err != nil {
					t.Fatal(err)
				}
				for _, fact := range facts {
					if fact.OpID == "seed/fee/baseline/commit" {
						raw, _ := json.Marshal(map[string]any{"seq": fact.Seq, "hash": fact.Hash})
						f.mu.Lock()
						f.data[f.cfg.Prefix+"log:fee:head"] = raw
						f.mu.Unlock()
						break
					}
				}
			case "fee-rollback-postseed":
				f.mu.Lock()
				f.data[f.cfg.Prefix+"log:fee:head"] = feeSeedHead
				f.mu.Unlock()
			case "dun-tag-rollback":
				facts, err := readStore.Load(t.Context(), "dun")
				if err != nil {
					t.Fatal(err)
				}
				for _, fact := range facts {
					if fact.OpID == "seed/dun/baseline/commit" {
						raw, _ := json.Marshal(map[string]any{"seq": fact.Seq, "hash": fact.Hash})
						f.mu.Lock()
						f.data[f.cfg.Prefix+"log:dun:head"] = raw
						f.mu.Unlock()
						break
					}
				}
			}

			n := f.count()
			next := f.open(t)
			err := next.initialize(seed.Options{})
			if f.count() != n {
				t.Fatal("冷重启期间发生意外写入")
			}
			if mode == "clean" {
				if err != nil || gateStatus(next) != 200 {
					t.Fatalf("正常冷重启失败：%v", err)
				}
				agentFacts, err := next.log.Load(t.Context(), "agents")
				if err != nil {
					t.Fatal(err)
				}
				av, err := store.ProjectAgents(agentFacts)
				if err != nil || len(av.Agents) != 9 || av.Agents["qa-agent"] == nil || av.Agents["dun-agent"] == nil {
					t.Fatalf("冷重启后 Agent 投影不完整：%v %d", err, len(av.Agents))
				}
				return
			}
			if err == nil || gateStatus(next) != 503 || next.ready.Load() {
				t.Fatalf("模式 %s 应在冷重启时拒绝，实际 err=%v gate=%d", mode, err, gateStatus(next))
			}
		})
	}
}

// TestPrivateDemoInFlightWriteBlockedOnLeaseLoss 覆盖阻断项 #4：
// 已越过 gate 的处理器、脱离请求上下文的后台写、正在网络中等待响应的在途写以及并发竞态写入，
// 在租约失证后均被立刻拦截且不重试。
func TestPrivateDemoInFlightWriteBlockedOnLeaseLoss(t *testing.T) {
	t.Run("越过gate与后台脱离ctx在失证后零写入", func(t *testing.T) {
		f := newDemoFixture(t)
		l := f.open(t)
		if err := l.initialize(seed.Options{}); err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		proceed := make(chan struct{})
		handlerErr := make(chan error, 1)
		handler := l.gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(entered)
			<-proceed
			// 即便处理器忽略 r.Context() 并用 context.Background() / WithoutCancel 写双账，也必须被写闸门拦截。
			_, err1 := l.log.Append(context.Background(), "fee", store.FactItemNote, "BA", store.ItemNote{ID: "US-01", Text: "失证在途写"})
			_, err2 := l.log.Shared().Append(context.WithoutCancel(r.Context()), store.UnitsLog, store.FactBRDSaved, "PA", map[string]string{"proj": "p1", "v": "v9.9", "text": "失证写根账"})
			if !errors.Is(err1, dapr.ErrWriteBlocked) || !errors.Is(err2, dapr.ErrWriteBlocked) {
				handlerErr <- fmt.Errorf("未按 ErrWriteBlocked 拦截: err1=%v err2=%v", err1, err2)
				return
			}
			handlerErr <- nil
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		done := make(chan struct{})
		go func() {
			defer close(done)
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/write", nil))
		}()
		<-entered
		before := f.count()
		f.disconnect(false)
		select {
		case <-l.ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("失证未触发租约取消")
		}
		close(proceed)
		<-done
		if err := <-handlerErr; err != nil {
			t.Fatal(err)
		}
		if f.count() != before {
			t.Fatalf("失证后仍有写入到达状态存储：%d -> %d", before, f.count())
		}
	})

	t.Run("网络在途写被失证立即中止", func(t *testing.T) {
		f := newDemoFixture(t)
		l := f.open(t)
		if err := l.initialize(seed.Options{}); err != nil {
			t.Fatal(err)
		}
		inFlight := make(chan struct{})
		releaseSrv := make(chan struct{})
		t.Cleanup(func() { close(releaseSrv) })
		f.mu.Lock()
		f.beforeWrite = func(ctx context.Context) bool {
			select {
			case <-inFlight:
			default:
				close(inFlight)
			}
			select {
			case <-ctx.Done():
				return false
			case <-releaseSrv:
				return false
			}
		}
		f.mu.Unlock()
		before := f.count()
		errCh := make(chan error, 1)
		go func() {
			_, err := l.log.Append(context.Background(), "fee", store.FactItemNote, "BA", store.ItemNote{ID: "US-01", Text: "卡在网络上的写"})
			errCh <- err
		}()
		<-inFlight
		l.revoke()
		select {
		case err := <-errCh:
			if !errors.Is(err, dapr.ErrWriteBlocked) {
				t.Fatalf("在途写应返回 ErrWriteBlocked，实际 %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("在途写未在失证后立即中止")
		}
		if f.count() != before {
			t.Fatalf("被中止的在途写不应落盘：%d -> %d", before, f.count())
		}
	})

	t.Run("并发写入与失证竞态安全", func(t *testing.T) {
		f := newDemoFixture(t)
		l := f.open(t)
		if err := l.initialize(seed.Options{}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range 8 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				<-start
				for j := range 20 {
					_, _ = l.log.Append(context.Background(), "fee", store.FactItemNote, "BA", store.ItemNote{
						ID:   "US-01",
						Text: fmt.Sprintf("w-%d-%d", id, j),
					})
				}
			}(i)
		}
		close(start)
		time.Sleep(5 * time.Millisecond)
		l.revoke()
		wg.Wait()
		afterRevoke := f.count()
		// 失证收尾后绝不能再接受任何写入。
		if _, err := l.log.Append(context.Background(), "fee", store.FactItemNote, "BA", store.ItemNote{ID: "US-01", Text: "late"}); !errors.Is(err, dapr.ErrWriteBlocked) {
			t.Fatalf("失证后仍允许写入：%v", err)
		}
		if f.count() != afterRevoke {
			t.Fatalf("失证后写入计数增长：%d -> %d", afterRevoke, f.count())
		}
	})
}

// TestPrivateDemoSeedOptionsSandboxConflict 覆盖阻断项 #1：
// 新卷启种在未配置 Docker 测试沙箱时不再因缺少 BACKLOG_TEST_GO_IMAGE / SOCKET 而失败冻结，
// 仍执行真实 Go 构建与 Agent 定义校验、不伪造 PBC 测试条数、GET /api/projects/p1/orch 返回四单元且共享根账零写入；
// 显式配置了残缺测试沙箱变量时仍快速失败；默认部署行为不变。
func TestPrivateDemoSeedOptionsSandboxConflict(t *testing.T) {
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "")
	t.Setenv("BACKLOG_TEST_DOCKER_SOCKET", "")
	t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", "")

	f := newDemoFixture(t)
	// 单独的共用根账服务，验证私有演示全流程对共用根账零写入。
	var commonWrites atomic.Int32
	commonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			commonWrites.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer commonSrv.Close()
	commonStore := store.New(dapr.New(commonSrv.URL), "statestore", "")

	l := f.open(t)
	workDir := filepath.Join(t.TempDir(), "work")
	artDir := filepath.Join(t.TempDir(), "artifacts")
	execPipe, err := pipeline.New(l.log, workDir)
	if err != nil {
		t.Fatal(err)
	}
	execPipe.Store = artifacts.New(artDir)

	if err := l.initialize(seedOptionsFor(execPipe, true)); err != nil {
		t.Fatalf("无 Docker 测试沙箱时新卷启种不应失败：%v", err)
	}
	if commonWrites.Load() != 0 {
		t.Fatalf("共用根账出现意外写入：%d", commonWrites.Load())
	}
	if facts, err := commonStore.Load(t.Context(), store.UnitsLog); err != nil || len(facts) != 0 {
		t.Fatalf("共用根账应保持为空：%d %v", len(facts), err)
	}

	// 验证真实 Go 构建摘要、Agent 校验事实与零伪造 PBC 测试事实。
	for _, pbc := range []string{"fee", "dun"} {
		facts, err := l.log.Load(t.Context(), pbc)
		if err != nil {
			t.Fatal(err)
		}
		v, err := store.Project(pbc, facts)
		if err != nil || len(v.Commits) == 0 || !strings.HasPrefix(v.Commits[0].Digest, "sha256:") || !v.Binaries[v.Commits[0].No] {
			t.Fatalf("%s 应具备真实 Go 构建二进制摘要：err=%v commits=%+v", pbc, err, v.Commits)
		}
		for _, fact := range facts {
			if fact.Type == store.FactTestRun {
				t.Fatalf("%s 未启用沙箱测试时不得伪造 test.run", pbc)
			}
		}
	}
	for _, ag := range []string{"qa", "dunx"} {
		facts, err := l.log.Load(t.Context(), ag)
		if err != nil {
			t.Fatal(err)
		}
		if !store.HasOp(facts, "seed/"+ag+"/baseline/test") {
			t.Fatalf("Agent 单元 %s 应执行进程内定义校验", ag)
		}
	}

	// 通过真实 BFF 路由核对 GET /api/projects/p1/orch 返回 fee/qa/dun/dunx 且 2 就绪 / 2 阻塞。
	srv := bff.NewServer(l.log, l.log.Client(), bff.NewSessions([]byte("test-secret-key-32-bytes-minimum!")), "dapr")
	rec := httptest.NewRecorder()
	l.gate(srv.Handler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/projects/p1/orch", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/projects/p1/orch=%d body=%s", rec.Code, rec.Body.String())
	}
	var orch struct {
		Proj  string `json:"proj"`
		Units []struct {
			ID     string `json:"id"`
			Ready  bool   `json:"ready"`
			Digest string `json:"digest"`
		} `json:"units"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &orch); err != nil {
		t.Fatal(err)
	}
	if orch.Proj != "p1" || len(orch.Units) != 4 {
		t.Fatalf("orch 单元数不符：proj=%q len=%d body=%s", orch.Proj, len(orch.Units), rec.Body.String())
	}
	readyByID := map[string]bool{}
	for _, u := range orch.Units {
		if !strings.HasPrefix(u.Digest, "sha256:") {
			t.Fatalf("单元 %s 缺少真实摘要：%q", u.ID, u.Digest)
		}
		readyByID[u.ID] = u.Ready
	}
	wantReady := map[string]bool{"fee": false, "qa": true, "dun": true, "dunx": false}
	if !reflect.DeepEqual(readyByID, wantReady) {
		t.Fatalf("orch 就绪状态不符：got=%v want=%v", readyByID, wantReady)
	}

	// 显式配置了测试沙箱变量但缺少 socket 时必须快速失败，不能静默绕过。
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "sha256:"+strings.Repeat("1", 64))
	optsBroken := seedOptionsFor(execPipe, true)
	if _, _, _, err := optsBroken.Test(t.Context(), "fee", "1.0.1", domain.KindPBC, map[string]string{"go.mod": "module x\n"}); err == nil || errors.Is(err, seed.ErrTestSkipped) {
		t.Fatalf("显式配置残缺沙箱时应快速失败而非跳过：%v", err)
	}
	// 默认部署模式（privateDemo=false）不受私有演示豁免影响。
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "")
	optsLegacy := seedOptionsFor(execPipe, false)
	if _, _, _, err := optsLegacy.Test(t.Context(), "fee", "1.0.1", domain.KindPBC, map[string]string{"go.mod": "module x\n"}); err == nil || errors.Is(err, seed.ErrTestSkipped) {
		t.Fatalf("默认部署应保留原有沙箱校验行为：%v", err)
	}
}

func TestPrivateDemoRestartFields(t *testing.T) {
	hash := "sha256:" + strings.Repeat("a", 64)
	frame := func() map[string]any {
		out := map[string]any{"v": 1, "op": "begin", "phase": "restart", "nonce": "n", "proof": "p", "lease": "l"}
		for _, name := range seed.PrivateDemoLedgers {
			if name == "projects" || name == "releases" {
				out[name+"Seq"] = "0"
				out[name+"Head"] = "empty"
			} else {
				out[name+"Seq"] = "123"
				out[name+"Head"] = hash
			}
		}
		return out
	}
	allowed := func(fields map[string]any) bool {
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		_, err = demoResponse(b)
		return err == nil
	}
	if !allowed(frame()) {
		t.Fatal("合法非固定序号及显式空账被拒绝")
	}
	for _, name := range seed.PrivateDemoLedgers {
		for _, suffix := range []string{"Seq", "Head"} {
			key := name + suffix
			f := frame()
			delete(f, key)
			if allowed(f) {
				t.Fatal("缺少字段", key)
			}
			for _, v := range []any{nil, 0, true, "", " leading"} {
				f[key] = v
				if allowed(f) {
					t.Fatalf("%s 接受 %v", key, v)
				}
			}
		}
	}
	for _, seq := range []string{"-1", "-0", "01", " 1", "+1", "1.0", "1e2", "0", "12345678901234567890123456789"} {
		f := frame()
		f["unitsSeq"] = seq
		if allowed(f) {
			t.Fatal("序号格式或空头组合未拒绝", seq)
		}
	}
	for _, head := range []string{hash[7:], hash[:len(hash)-1], strings.ToUpper(hash), hash + "0", "empty"} {
		f := frame()
		f["unitsHead"] = head
		if allowed(f) {
			t.Fatal("非法头未拒绝", head)
		}
	}
	for _, pair := range [][2]string{{"begin", "fresh"}, {"check", "restart"}, {"check", "fresh"}, {"check", "ready"}, {"complete", "ready"}} {
		f := frame()
		f["op"], f["phase"] = pair[0], pair[1]
		if allowed(f) {
			t.Fatal("其他帧收到封存字段", pair)
		}
	}
	f := frame()
	f["projectsHead"] = hash
	if allowed(f) {
		t.Fatal("空账未要求 empty")
	}
}

func TestPrivateDemoRejectRestartProof(t *testing.T) {
	for _, fault := range []string{"missing-tip", "missing-agents", "wrong-units", "wrong-projects", "wrong-agents", "wrong-fee", "bad-seq", "wrong-count"} {
		t.Run(fault, func(t *testing.T) {
			f := newDemoFixture(t)
			if err := f.open(t).initialize(seed.Options{}); err != nil {
				t.Fatal(err)
			}
			f.disconnect(true)
			n := f.count()
			f.inject(fault)
			l := f.open(t)
			if l.initialize(seed.Options{}) == nil || gateStatus(l) != 503 || l.ready.Load() || f.count() != n {
				t.Fatal("缺证或错误封存值仍放行或写入")
			}
		})
	}
}
