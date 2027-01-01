// Package deployer 是真实的部署：把构建产物跑起来，等它真的健康了才算部署成功。
//
// 以前的 Deploy 拼一个假 URL 就写一条 deploy.succeeded 事实，
// 于是「已部署」这件事没有任何东西可以验证。这里的部署是真的：
//
//   - 起进程（构建产物的二进制），部署器向应用提供监听端口
//   - 轮询 /healthz，直到真的返回 200
//   - 记录真实 URL、端口、进程号；换版本时先停旧进程
//   - 回滚 = 停掉进程，端口释放
//
// 它不假装自己是 Kubernetes：这里是本机进程部署，接口留着，
// 接真集群时换掉这一层实现即可（上层契约不变）。
package deployer

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// gracefulStopTimeout 是向旧进程发送 SIGTERM 后等待其优雅退出的最长时限；
// 超时仍未退出时再降级发送 SIGKILL，避免换版本瞬间硬杀导致本地数据库/状态文件损坏。
// 声明为包级变量，供单测覆写为短超时（如 200ms）以验证降级逻辑。
var gracefulStopTimeout = 10 * time.Second

// hostDaprEnvKeys 是工作台自身连接 Dapr sidecar 所用的环境变量。
// 本机预览子进程若从宿主机默认继承，会误连工作台 Dapr sidecar 导致状态串库，
// 因此默认从继承环境中剥离，仅保留调用方显式传入的配置。
var hostDaprEnvKeys = map[string]struct{}{
	"DAPR_HTTP_PORT":     {},
	"DAPR_HTTP_ENDPOINT": {},
	"DAPR_GRPC_PORT":     {},
	"DAPR_API_TOKEN":     {},
}

func envKey(entry string) string {
	if i := strings.IndexByte(entry, '='); i >= 0 {
		return entry[:i]
	}
	return entry
}

// sanitizeChildEnv 从继承自宿主机的 baseEnv 中剥离工作台 Dapr 环境变量，
// 并保留调用方通过 extraEnv 显式传入的所有变量（包括显式指定的 DAPR_*）。
func sanitizeChildEnv(baseEnv, extraEnv []string) []string {
	out := make([]string, 0, len(baseEnv)+len(extraEnv))
	for _, entry := range baseEnv {
		if _, strip := hostDaprEnvKeys[envKey(entry)]; strip {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, extraEnv...)
	return out
}

func hasEnvPrefix(cmdEnv, hostEnv []string) bool {
	if len(hostEnv) == 0 || len(cmdEnv) < len(hostEnv) {
		return false
	}
	for i, entry := range hostEnv {
		if cmdEnv[i] != entry {
			return false
		}
	}
	return true
}

// sanitizeCommandEnv 兼容 DeployCommand 直接传入 cmd 的路径：
// - cmd.Env 为 nil（默认继承宿主机环境）时剥离宿主机 DAPR_*；
// - cmd.Env 以宿主机 os.Environ() 为前缀追加额外变量（如 deployJavaJar）时，剥离继承前缀中的 DAPR_* 并保留尾部显式追加项；
// - 调用方完全自定义 cmd.Env 时尊重显式配置。
func sanitizeCommandEnv(cmdEnv, hostEnv []string) []string {
	if cmdEnv == nil {
		return sanitizeChildEnv(hostEnv, nil)
	}
	if hasEnvPrefix(cmdEnv, hostEnv) {
		return sanitizeChildEnv(cmdEnv[:len(hostEnv)], cmdEnv[len(hostEnv):])
	}
	out := make([]string, len(cmdEnv))
	copy(out, cmdEnv)
	return out
}

// Instance 是一个正在跑的部署。
type Instance struct {
	// RuntimeID 按 (scope, pbc, env) 确定性生成，保证同单元同环境换版本重启后
	// 浏览器预览子域保持稳定，不重置 Cookie / localStorage / sessionStorage。
	RuntimeID string `json:"-"`
	// 只有遵循部署器分配地址的实例才可从浏览器域转发请求。
	BrowserReady bool   `json:"-"`
	PBC          string `json:"pbc"`
	Env          string `json:"env"`
	Commit       string `json:"commit"`
	Digest       string `json:"digest"`
	URL          string `json:"url"`
	Health       string `json:"health"`
	PID          int    `json:"pid"`
	Started      string `json:"started"`
	// StartedAt 精确记录本次进程启动时刻（RFC3339Nano UTC），与 Commit / Digest 共同用于版本与重启对账。
	StartedAt string `json:"startedAt,omitempty"`
}

// Deployer 管理本机上的部署实例：同 (pbc, env) 只有一个活着的。
// 不同 env 各自登记、各自活着（#19）：收的时候只收指定的那一份，不连坐别的环境。
type Deployer struct {
	launchMu sync.Mutex
	mu       sync.Mutex
	running  map[string]*proc
	HealthTO time.Duration
	// BinaryDir 是部署时的可执行文件目录（构建产物已落地）。
	BinaryDir string
	// Scope 用于隔离同一宿主机上不同账本前缀/工作区的稳定预览子域；
	// 为空时自动按 LEDGER_PREFIX / WORK_DIR 派生。
	Scope string
}

type proc struct {
	inst *Instance
	cmd  *exec.Cmd
	// done 在进程退出且被 Wait 回收之后关闭。
	// 它是「还活着吗」的唯一可靠判据：进程自己崩了，只有 Wait 能知道。
	done chan struct{}
}

// New 造一个部署器。
func New() *Deployer {
	return &Deployer{running: map[string]*proc{}, HealthTO: 30 * time.Second}
}

// StableRuntimeID 按 (scope, pbc, env) 生成确定性、DNS 标签合规（RFC 1123）的稳定运行标识：
// 格式固定为 u-<12位小写十六进制>，总长 14 字节，安全落入单段子域长度上限（63 字节）。
// 同工作区/账本下的同 (pbc, env) 重启或换版本时复用该标识，保持浏览器预览 Origin 稳定；
// 不同账本、不同单元或不同环境（如 test vs SIT）严格隔离为不同子域。
func StableRuntimeID(scope, pbc, env string) string {
	normScope := strings.TrimSpace(scope)
	normPBC := strings.TrimSpace(pbc)
	normEnv := strings.ToLower(strings.TrimSpace(env))
	payload := fmt.Sprintf("%d:%s|%d:%s|%d:%s", len(normScope), normScope, len(normPBC), normPBC, len(normEnv), normEnv)
	sum := sha256.Sum256([]byte(payload))
	return "u-" + hex.EncodeToString(sum[:])[:12]
}

// RuntimeIDFor 返回当前部署器为指定 (pbc, env) 分配的稳定运行标识。
func (d *Deployer) RuntimeIDFor(pbc, env string) string {
	return StableRuntimeID(d.runtimeScope(), pbc, env)
}

func (d *Deployer) runtimeScope() string {
	if d != nil {
		if s := strings.TrimSpace(d.Scope); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(os.Getenv("LEDGER_PREFIX")); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv("WORK_DIR")); s != "" {
		return s
	}
	return ""
}

// listenLine 匹配进程打印的 `listen=127.0.0.1:34567`。
var listenLine = regexp.MustCompile(`listen=(\S+)`)

// Deploy 启动构建产物，等它健康，返回真实实例。
//
// binary 是构建产物的路径；它必须来自 build.succeeded 事实指向的那个文件。
func (d *Deployer) Deploy(ctx context.Context, pbc, env, commit, digest, binary string, extraEnv ...string) (*Instance, error) {
	cmd := exec.Command(binary)
	cmd.Env = sanitizeChildEnv(os.Environ(), extraEnv)
	return d.deployCommand(ctx, pbc, env, commit, digest, cmd, nil, true)
}

// DeployCommand 与原生二进制共用登记、健康检查和进程回收。cleanup 释放本次启动的临时产物。
func (d *Deployer) DeployCommand(ctx context.Context, pbc, env, commit, digest string, cmd *exec.Cmd, cleanup func()) (*Instance, error) {
	return d.deployCommand(ctx, pbc, env, commit, digest, cmd, cleanup, false)
}

func (d *Deployer) deployCommand(ctx context.Context, pbc, env, commit, digest string, cmd *exec.Cmd, cleanup func(), envSanitized bool) (*Instance, error) {
	registered := false
	defer func() {
		if !registered && cleanup != nil {
			cleanup()
		}
	}()
	// 同一运行目录不能被两个并发启动的版本同时写入。
	d.launchMu.Lock()
	defer d.launchMu.Unlock()
	// 同 (pbc, env) 换版本：先把旧的那个让出来。注意这里只能摘自己那一份——
	// 走 Stop 的话，它「没找到就按 pbc 兜底」的分支会把同一单元**别的环境**
	// 刚起来的进程一起收掉（#19：SIT 刚上线，UAT 一部署它就死了）。
	old := d.take(key(pbc, env))
	if old != nil {
		slog.Info("同 (pbc, env) 换版本，先停旧的", "pbc", pbc, "env", env, "pid", old.inst.PID)
		stopProc(old)
	}

	// 浏览器入口只信部署器分配的端口，避免进程的 listen 日志改变代理目标。旧制品仍可走原健康检查。
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("分配部署端口失败：%w", err)
	}
	assigned := listener.Addr().String()
	if err := listener.Close(); err != nil {
		return nil, fmt.Errorf("释放部署端口失败：%w", err)
	}
	var baseEnv []string
	if envSanitized {
		baseEnv = make([]string, len(cmd.Env), len(cmd.Env)+3)
		copy(baseEnv, cmd.Env)
	} else {
		baseEnv = sanitizeCommandEnv(cmd.Env, os.Environ())
	}
	cmd.Env = append(baseEnv, "ADDR="+assigned, "ENV="+env, "COMMIT="+commit)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动进程失败：%w", err)
	}

	addrCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if m := listenLine.FindStringSubmatch(sc.Text()); m != nil {
				select {
				case addrCh <- m[1]:
				default:
				}
			}
		}
	}()

	var addr string
	select {
	case addr = <-addrCh:
	case <-time.After(10 * time.Second):
		kill(cmd)
		return nil, fmt.Errorf("进程没有报告监听地址")
	case <-ctx.Done():
		kill(cmd)
		return nil, ctx.Err()
	}

	now := time.Now()
	inst := &Instance{
		RuntimeID: d.RuntimeIDFor(pbc, env), BrowserReady: addr == assigned, PBC: pbc, Env: env, Commit: commit, Digest: digest,
		URL: "http://" + addr, PID: cmd.Process.Pid,
		Started:   now.Format("01-02 15:04:05"),
		StartedAt: now.UTC().Format(time.RFC3339Nano),
	}
	if err := d.waitHealth(ctx, inst.URL); err != nil {
		kill(cmd)
		return nil, err
	}
	inst.Health = "200 OK"

	// 注册前先把「谁负责 Wait」定下来：进程退出由这个 goroutine 发现并回收，
	// 不靠信号探测（僵尸进程对信号 0 也会应答，探测不出它已经死了）。
	p := &proc{inst: inst, cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		if cleanup != nil {
			cleanup()
		}
		close(p.done)
	}()

	d.mu.Lock()
	// 登记的同一刻就派一个哨兵盯着 reaper：进程自己退出/被杀之后，这张表必须跟着清掉。
	// 不这样做的话，表里留着一个已经死掉的 proc，「同 (pbc, env) 只有一个活着的」就成了假话：
	// 回滚 Stop 收的是这个死条目，真正占着端口的那次部署（同 pbc、另一个 env 键）就漏掉了（#41 自测遇过）。
	// 顺带把 PID 落日志：进程没被收掉时，日志里能直接看到是哪一个。
	slog.Info("部署进程已起", "pbc", pbc, "env", env, "pid", inst.PID, "url", inst.URL, "key", key(pbc, env))
	// 登记之前再看一眼：Deploy 开头停旧进程之后、登记之前，可能已经有同一个键的新进程登记进来
	// （并发发布同一个单元）。直接覆盖会让先登记的那个变成没人认领的孤儿。
	// 注意这里也不能走 Stop：这条路径上另一个环境可能刚登记好，按 pbc 兜底会把它一起收掉（#19）。
	prev, had := d.running[key(pbc, env)]
	d.running[key(pbc, env)] = p
	d.mu.Unlock()
	if had && prev != nil && prev != p {
		slog.Warn("同一 (pbc, env) 已有登记的进程，覆盖前先收掉旧的", "pbc", pbc, "env", env, "旧pid", prev.inst.PID, "新pid", inst.PID)
		stopProc(prev)
	}
	go func() {
		<-p.done
		d.mu.Lock()
		if d.running[key(pbc, env)] == p {
			delete(d.running, key(pbc, env))
			slog.Info("部署进程自行退出，已从登记表移除", "pbc", pbc, "env", env, "pid", inst.PID)
		}
		d.mu.Unlock()
	}()
	registered = true
	return inst, nil
}

// Instance 返回已启动且尚未退出的本地进程。
func (d *Deployer) Instance(pbc, env string) (Instance, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.running[key(pbc, env)]
	if p != nil {
		select {
		case <-p.done:
		default:
			return *p.inst, true
		}
	}
	return Instance{}, false
}

// kill 杀掉进程并回收它。
//
// 只 Kill 不 Wait 会留下僵尸：进程已经死了，但没被 wait 过的子进程
// 会一直挂在父进程的名下（ps 里是 defunct）。
// 只用在「还没交给 proc 的 reaper」的那些路径上。
func kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

// stopProc 优雅停掉一个已登记的进程，并等它的 reaper 收完：
// 先发 SIGTERM 给子进程留出刷盘和关闭本地库（H2/SQLite/JSON）的窗口，
// 仅在超出 gracefulStopTimeout 仍未退出时再降级 SIGKILL 强杀。
func stopProc(p *proc) {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	select {
	case <-p.done:
		return
	default:
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		// 进程可能已先一步退出（如 os.ErrProcessDone / ESRCH），无需继续等待或强杀。
		return
	}
	timeout := gracefulStopTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	timer := time.NewTimer(timeout)
	select {
	case <-p.done:
		timer.Stop()
		return
	case <-timer.C:
	}
	slog.Warn("部署进程未在优雅停机窗口内退出，降级发送 SIGKILL",
		"pid", p.cmd.Process.Pid, "timeout", timeout)
	_ = p.cmd.Process.Kill()
	killTimer := time.NewTimer(3 * time.Second)
	defer killTimer.Stop()
	select {
	case <-p.done:
	case <-killTimer.C:
	}
}

// waitHealth 轮询健康检查，直到 200 或超时。
//
// 部署成功的判据是「它真的能应答」，不是「进程起来了」。
func (d *Deployer) waitHealth(ctx context.Context, base string) error {
	to := d.HealthTO
	if to <= 0 {
		to = 30 * time.Second
	}
	deadline := time.Now().Add(to)
	client := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var last string
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			code := resp.StatusCode
			resp.Body.Close()
			if code == http.StatusOK {
				return nil
			}
			last = "健康检查返回 " + strconv.Itoa(code)
		} else {
			last = err.Error()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("健康检查超时（%s）", last)
}

// take 从登记表里摘掉一个键对应的进程（不收）。摘不到返回 nil。
func (d *Deployer) take(k string) *proc {
	d.mu.Lock()
	p := d.running[k]
	delete(d.running, k)
	d.mu.Unlock()
	return p
}

// Stop 停掉某个 (pbc, env) 的部署进程。回滚走这里。
func (d *Deployer) Stop(pbc, env string) {
	k := key(pbc, env)
	d.mu.Lock()
	p := d.running[k]
	delete(d.running, k)
	d.mu.Unlock()
	if p == nil {
		// 「回滚了但进程还在应答」比「多杀一个」严重，所以这一下按 pbc 兜底：同 pbc 名下
		// 还活着的部署都收掉。但要说是谁按的——并发发布同一个单元到别的环境时，
		// 这一下收掉的正是那个环境**刚起来**的进程（#19：SIT 刚 201，UAT 一失败它就死了）。
		// 正常回滚的调用方先找准自己的 (pbc, env)，不会走到这里，所以这里如实记 WARN。
		var extra []*proc
		d.mu.Lock()
		for kk, pp := range d.running {
			if strings.HasPrefix(kk, pbc+"/") {
				extra = append(extra, pp)
				delete(d.running, kk)
			}
		}
		d.mu.Unlock()
		for _, pp := range extra {
			slog.Warn("Stop 没找到该 (pbc, env) 的登记，按 pbc 兜底收掉", "pbc", pbc, "env", env,
				"foundEnv", pp.inst.Env, "pid", pp.inst.PID)
			stopProc(pp)
		}
		slog.Info("Stop：登记表里没有对应进程", "pbc", pbc, "env", env, "兜底收掉", len(extra))
		return
	}
	stopProc(p)
	select {
	case <-p.done:
		slog.Info("Stop：已收掉部署进程", "pbc", pbc, "env", env, "pid", p.inst.PID)
	case <-time.After(3 * time.Second):
		slog.Error("Stop：进程 3s 内没收掉", "pbc", pbc, "env", env, "pid", p.inst.PID)
	}
}

func (d *Deployer) StopRuntime(pbc, env, runtimeID string) bool {
	return d.StopInstance(pbc, env, runtimeID, "")
}

// StopInstance 仅停止同时匹配 runtimeID 与（若指定）监听地址 url 的当前运行实例，
// 避免稳定 RuntimeID 跨版本复用时误停并发换版后已接管的新进程。
func (d *Deployer) StopInstance(pbc, env, runtimeID, url string) bool {
	if runtimeID == "" {
		return false
	}
	k := key(pbc, env)
	d.mu.Lock()
	p := d.running[k]
	if p == nil || p.inst.RuntimeID != runtimeID || (url != "" && p.inst.URL != url) {
		d.mu.Unlock()
		return false
	}
	delete(d.running, k)
	d.mu.Unlock()
	stopProc(p)
	return true
}

// StopUnit 停止并摘除指定交付单元在全部环境下的本机运行进程，返回实际停止的进程数（#IL7NK9）。
func (d *Deployer) StopUnit(unitID string) int {
	unitID = strings.TrimSpace(unitID)
	if d == nil || unitID == "" {
		return 0
	}
	prefix := unitID + "/"
	var targets []*proc
	d.mu.Lock()
	for k, p := range d.running {
		if strings.HasPrefix(k, prefix) || (p != nil && p.inst != nil && p.inst.PBC == unitID) {
			targets = append(targets, p)
			delete(d.running, k)
		}
	}
	d.mu.Unlock()
	if len(targets) == 0 {
		return 0
	}
	var wg sync.WaitGroup
	for _, p := range targets {
		wg.Add(1)
		go func(target *proc) {
			defer wg.Done()
			stopProc(target)
		}(p)
	}
	wg.Wait()
	return len(targets)
}

// UnitInstances 返回指定交付单元当前存活的全部本机部署实例快照（供 delete-plan 预检展示）。
func (d *Deployer) UnitInstances(unitID string) []Instance {
	unitID = strings.TrimSpace(unitID)
	if d == nil || unitID == "" {
		return nil
	}
	prefix := unitID + "/"
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Instance
	for k, p := range d.running {
		if p == nil || p.inst == nil {
			continue
		}
		if strings.HasPrefix(k, prefix) || p.inst.PBC == unitID {
			select {
			case <-p.done:
				continue
			default:
				out = append(out, *p.inst)
			}
		}
	}
	return out
}

// StopAll 停掉所有还在跑的部署。
//
// 进程是这个部署器起的，就得由它收。服务退出时不收，
// 每次验收都会在机器上留一堆没人管的进程——部署「成功」了，
// 产物却赖着不走。
func (d *Deployer) StopAll() {
	d.mu.Lock()
	ps := make([]*proc, 0, len(d.running))
	for _, p := range d.running {
		ps = append(ps, p)
	}
	d.running = map[string]*proc{}
	d.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range ps {
		wg.Add(1)
		go func(target *proc) {
			defer wg.Done()
			stopProc(target)
		}(p)
	}
	wg.Wait()
}

// Running 列出当前活着的部署。
func (d *Deployer) Running() []Instance {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Instance, 0, len(d.running))
	for _, p := range d.running {
		out = append(out, *p.inst)
	}
	return out
}

// Alive 判定某个部署是否还在跑。
//
// 判据是 reaper 有没有收完，不是 ProcessState，也不是信号探测：
// ProcessState 只有 Wait 之后才填；而僵尸进程对信号 0 照样应答，
// 探测不出它已经死了。
func (d *Deployer) Alive(pbc, env string) bool {
	d.mu.Lock()
	p := d.running[key(pbc, env)]
	d.mu.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func key(pbc, env string) string { return pbc + "/" + env }

// ProbeHealth 探测一个 URL 现在是否还健康。发布页的「还活着吗」用它。
func ProbeHealth(ctx context.Context, base string) (int, string) {
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/healthz", nil)
	if err != nil {
		return 0, err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Status
}
