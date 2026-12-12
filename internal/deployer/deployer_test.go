package deployer

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 进程是自己起的，就得由自己收。
//
// 早先的版本只在换版本/回滚时停旧进程，服务退出时不收：
// 每跑一轮验收就在机器上多留一个，服务一停全成孤儿。
func TestStopAllReapsProcesses(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("环境里没有 sleep，跳过")
	}
	d := New()
	cmd := exec.Command(sleep, "300")
	if err := cmd.Start(); err != nil {
		t.Skip("起不了进程，跳过")
	}
	p := &proc{inst: &Instance{PBC: "fee", Env: "test", PID: cmd.Process.Pid}, cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	d.mu.Lock()
	d.running[key("fee", "test")] = p
	d.mu.Unlock()

	if !d.Alive("fee", "test") {
		t.Fatal("刚起的进程应算活着")
	}
	d.StopAll()
	if d.Alive("fee", "test") {
		t.Fatal("StopAll 之后不该还活着")
	}
	if len(d.Running()) != 0 {
		t.Fatalf("StopAll 之后不该还有登记：%+v", d.Running())
	}
	// 真的收掉了，不只是从表里删了一条。读到值的 done 就是 reaper 的 Wait
	// 已返回的凭据——Wait 返回意味着进程被回收，不会留僵尸。
	select {
	case <-p.done:
	case <-time.After(time.Second):
		t.Fatal("StopAll 之后进程没有被 wait 回收")
	}
}

// Alive 要问操作系统，不能拿 ProcessState 当判据——
// 那个字段只有 Wait 之后才填，进程自己崩了它也还是 nil。
func TestAliveNoticesProcessDeath(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("环境里没有 sleep，跳过")
	}
	d := New()
	cmd := exec.Command(sleep, "0") // 立刻退出
	if err := cmd.Start(); err != nil {
		t.Skip("起不了进程，跳过")
	}
	d.mu.Lock()
	p := &proc{inst: &Instance{PBC: "fee", Env: "test", PID: cmd.Process.Pid}, cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	d.running[key("fee", "test")] = p
	d.mu.Unlock()
	defer d.StopAll()

	time.Sleep(300 * time.Millisecond)
	if d.Alive("fee", "test") {
		t.Fatal("进程已经退出，Alive 不该说它活着")
	}
}

// TestDeployerHelperProcess 供优雅停机与环境变量清洗单测作为真实子进程运行。
func TestDeployerHelperProcess(t *testing.T) {
	mode := os.Getenv("I3_DEPLOYER_HELPER_MODE")
	if mode == "" {
		return
	}
	marker := os.Getenv("I3_HELPER_MARKER")
	switch mode {
	case "graceful-sigterm":
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGTERM)
		fmt.Println("ready")
		<-sigCh
		if marker != "" {
			_ = os.WriteFile(marker, []byte("graceful-exit"), 0o644)
		}
		os.Exit(0)
	case "ignore-sigterm":
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGTERM)
		fmt.Println("ready")
		<-sigCh
		if marker != "" {
			_ = os.WriteFile(marker, []byte("received-sigterm-ignored"), 0o644)
		}
		select {}
	case "env-server":
		ln, err := net.Listen("tcp", os.Getenv("ADDR"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		})
		mux.HandleFunc("/env", func(w http.ResponseWriter, _ *http.Request) {
			envMap := map[string]string{}
			for _, kv := range os.Environ() {
				if k, v, ok := strings.Cut(kv, "="); ok {
					envMap[k] = v
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(envMap)
		})
		srv := &http.Server{Handler: mux}
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGTERM)
		go func() {
			<-sigCh
			if marker != "" {
				_ = os.WriteFile(marker, []byte("graceful-redeploy"), 0o644)
			}
			_ = srv.Shutdown(context.Background())
			os.Exit(0)
		}()
		fmt.Fprintf(os.Stderr, "listen=%s\n", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
}

func startHelperProc(t *testing.T, mode, marker string) *proc {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDeployerHelperProcess$")
	cmd.Env = append(os.Environ(),
		"I3_DEPLOYER_HELPER_MODE="+mode,
		"I3_HELPER_MARKER="+marker,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &proc{
		inst: &Instance{PBC: "helper", Env: "test", PID: cmd.Process.Pid},
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			<-p.done
		}
	})
	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			ready <- sc.Text()
		}
	}()
	select {
	case line := <-ready:
		if line != "ready" {
			t.Fatalf("子进程就绪信号异常：%q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待子进程注册信号处理器超时")
	}
	return p
}

func TestStopProcGracefulSIGTERM(t *testing.T) {
	orig := gracefulStopTimeout
	gracefulStopTimeout = 5 * time.Second
	t.Cleanup(func() { gracefulStopTimeout = orig })

	marker := filepath.Join(t.TempDir(), "graceful.marker")
	p := startHelperProc(t, "graceful-sigterm", marker)

	start := time.Now()
	stopProc(p)
	elapsed := time.Since(start)

	select {
	case <-p.done:
	default:
		t.Fatal("stopProc 返回时进程应已被回收")
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("响应 SIGTERM 的进程应立即优雅退出，不应等到超时：耗时 %v", elapsed)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "graceful-exit" {
		t.Fatalf("子进程应收到 SIGTERM 并完成刷盘退出：data=%q err=%v", string(data), err)
	}
	if code := p.cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("优雅退出应返回退出码 0（非 SIGKILL），实际 %d", code)
	}
}

func TestStopProcFallbackSIGKILLOnTimeout(t *testing.T) {
	orig := gracefulStopTimeout
	gracefulStopTimeout = 200 * time.Millisecond
	t.Cleanup(func() { gracefulStopTimeout = orig })

	marker := filepath.Join(t.TempDir(), "ignore.marker")
	p := startHelperProc(t, "ignore-sigterm", marker)

	start := time.Now()
	stopProc(p)
	elapsed := time.Since(start)

	select {
	case <-p.done:
	default:
		t.Fatal("超时降级 SIGKILL 后进程应已被回收")
	}
	if elapsed < 180*time.Millisecond {
		t.Fatalf("未等待优雅停机超时即强杀：耗时 %v", elapsed)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("降级 SIGKILL 后回收过慢：耗时 %v", elapsed)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "received-sigterm-ignored" {
		t.Fatalf("应先发送 SIGTERM 再降级 SIGKILL：data=%q err=%v", string(data), err)
	}
	ws, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("超时后应降级为 SIGKILL 终止，实际 state=%v", p.cmd.ProcessState)
	}
}

func TestSanitizeChildEnvAndCommandEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HOME=/Users/demo",
		"DAPR_HTTP_PORT=3500",
		"DAPR_HTTP_ENDPOINT=http://127.0.0.1:3500",
		"DAPR_GRPC_PORT=50001",
		"DAPR_API_TOKEN=workbench-secret",
		"DAPR_STATE_STORE=statestore",
		"I3_DATA_DIR=/tmp/data",
	}
	envToMap := func(items []string) map[string]string {
		out := map[string]string{}
		for _, kv := range items {
			if k, v, ok := strings.Cut(kv, "="); ok {
				out[k] = v
			}
		}
		return out
	}

	got := envToMap(sanitizeChildEnv(base, nil))
	for _, stripped := range []string{"DAPR_HTTP_PORT", "DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN"} {
		if _, ok := got[stripped]; ok {
			t.Fatalf("应剥离宿主环境变量 %s，实际保留了 %q", stripped, got[stripped])
		}
	}
	if got["PATH"] != "/usr/bin" || got["I3_DATA_DIR"] != "/tmp/data" || got["DAPR_STATE_STORE"] != "statestore" {
		t.Fatalf("不应误删非宿主机 DAPR 端口/凭据变量：%v", got)
	}

	withExtra := envToMap(sanitizeChildEnv(base, []string{
		"DAPR_HTTP_PORT=13500",
		"DAPR_API_TOKEN=unit-token",
	}))
	if withExtra["DAPR_HTTP_PORT"] != "13500" || withExtra["DAPR_API_TOKEN"] != "unit-token" {
		t.Fatalf("显式 extraEnv 传入的 DAPR_* 应保留：%v", withExtra)
	}
	if _, ok := withExtra["DAPR_HTTP_ENDPOINT"]; ok {
		t.Fatalf("未显式覆盖的宿主 DAPR_HTTP_ENDPOINT 仍应剥离：%v", withExtra)
	}
	if _, ok := withExtra["DAPR_GRPC_PORT"]; ok {
		t.Fatalf("未显式覆盖的宿主 DAPR_GRPC_PORT 仍应剥离：%v", withExtra)
	}

	// 验证 DeployCommand 路径的 sanitizeCommandEnv 兼容三种形态。
	if m := envToMap(sanitizeCommandEnv(nil, base)); m["DAPR_HTTP_PORT"] != "" || m["DAPR_API_TOKEN"] != "" {
		t.Fatalf("cmd.Env==nil 时应剥离宿主 DAPR_*：%v", m)
	}
	inheritedWithHome := append(append([]string(nil), base...), "HOME=/tmp")
	if m := envToMap(sanitizeCommandEnv(inheritedWithHome, base)); m["DAPR_HTTP_PORT"] != "" || m["HOME"] != "/tmp" {
		t.Fatalf("append(os.Environ(), HOME=/tmp) 应剥离宿主 DAPR_* 且保留追加项：%v", m)
	}
	inheritedWithExplicitDapr := append(append([]string(nil), base...), "DAPR_HTTP_PORT=3500")
	if m := envToMap(sanitizeCommandEnv(inheritedWithExplicitDapr, base)); m["DAPR_HTTP_PORT"] != "3500" || m["DAPR_GRPC_PORT"] != "" {
		t.Fatalf("append(os.Environ(), 显式 DAPR_*) 应保留显式值并剥离其余宿主 DAPR_*：%v", m)
	}
	customOnly := []string{"PATH=/usr/bin", "DAPR_HTTP_PORT=13500"}
	if m := envToMap(sanitizeCommandEnv(customOnly, base)); m["DAPR_HTTP_PORT"] != "13500" {
		t.Fatalf("完全自定义的 cmd.Env 应保留显式 DAPR_*：%v", m)
	}
}

func fetchChildEnv(t *testing.T, baseURL string) map[string]string {
	t.Helper()
	resp, err := http.Get(baseURL + "/env")
	if err != nil {
		t.Fatalf("读取子进程 /env 失败：%v", err)
	}
	defer resp.Body.Close()
	var envMap map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&envMap); err != nil {
		t.Fatalf("解析 /env 响应失败：%v", err)
	}
	return envMap
}

func TestDeployAndDeployCommandSanitizeHostDaprEnv(t *testing.T) {
	t.Setenv("DAPR_HTTP_PORT", "3500")
	t.Setenv("DAPR_HTTP_ENDPOINT", "http://127.0.0.1:3500")
	t.Setenv("DAPR_GRPC_PORT", "50001")
	t.Setenv("DAPR_API_TOKEN", "workbench-secret")

	// 为 Deploy 路径准备一个可执行包装脚本，直接拉起本测试二进制的 env-server 模式。
	wrapper := filepath.Join(t.TempDir(), "env-server.sh")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestDeployerHelperProcess$\n", os.Args[0])
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	d := New()
	t.Cleanup(d.StopAll)
	ctx := context.Background()

	marker := filepath.Join(t.TempDir(), "redeploy.marker")
	inst1, err := d.Deploy(ctx, "orders", "test", "c1", "d1", wrapper,
		"I3_DEPLOYER_HELPER_MODE=env-server",
		"I3_HELPER_MARKER="+marker,
	)
	if err != nil {
		t.Fatalf("Deploy 失败：%v", err)
	}
	env1 := fetchChildEnv(t, inst1.URL)
	for _, key := range []string{"DAPR_HTTP_PORT", "DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN"} {
		if v, ok := env1[key]; ok {
			t.Fatalf("Deploy 路径未剥离宿主 %s=%q", key, v)
		}
	}

	// 同 (pbc, env) 换版本并显式通过 extraEnv 注入 DAPR_*：旧进程应收到 SIGTERM 优雅退出，新进程保留显式值。
	inst2, err := d.Deploy(ctx, "orders", "test", "c2", "d2", wrapper,
		"I3_DEPLOYER_HELPER_MODE=env-server",
		"DAPR_HTTP_PORT=13500",
		"DAPR_API_TOKEN=explicit-token",
	)
	if err != nil {
		t.Fatalf("换版本 Deploy 失败：%v", err)
	}
	markerData, err := os.ReadFile(marker)
	if err != nil || string(markerData) != "graceful-redeploy" {
		t.Fatalf("换版本时旧进程应收到 SIGTERM 优雅停机：data=%q err=%v", string(markerData), err)
	}
	env2 := fetchChildEnv(t, inst2.URL)
	if env2["DAPR_HTTP_PORT"] != "13500" || env2["DAPR_API_TOKEN"] != "explicit-token" {
		t.Fatalf("extraEnv 显式传入的 DAPR_* 应保留：got port=%q token=%q", env2["DAPR_HTTP_PORT"], env2["DAPR_API_TOKEN"])
	}
	for _, key := range []string{"DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT"} {
		if v, ok := env2[key]; ok {
			t.Fatalf("未显式传入的宿主 %s=%q 仍应被剥离", key, v)
		}
	}

	// DeployCommand 路径 1：cmd.Env == nil（默认继承宿主机环境）应剥离全部宿主 DAPR_*。
	t.Run("DeployCommand_NilEnv", func(t *testing.T) {
		t.Setenv("I3_DEPLOYER_HELPER_MODE", "env-server")
		cmd := exec.Command(os.Args[0], "-test.run=^TestDeployerHelperProcess$")
		inst, err := d.DeployCommand(ctx, "cmd-nil", "test", "c1", "d1", cmd, nil)
		if err != nil {
			t.Fatalf("DeployCommand(nil env) 失败：%v", err)
		}
		got := fetchChildEnv(t, inst.URL)
		for _, key := range []string{"DAPR_HTTP_PORT", "DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN"} {
			if v, ok := got[key]; ok {
				t.Fatalf("DeployCommand(nil env) 未剥离宿主 %s=%q", key, v)
			}
		}
	})

	// DeployCommand 路径 2：cmd.Env = append(os.Environ(), "HOME=/tmp")（如 deployJavaJar）应剥离宿主 DAPR_*。
	t.Run("DeployCommand_InheritedEnv", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDeployerHelperProcess$")
		cmd.Env = append(os.Environ(), "I3_DEPLOYER_HELPER_MODE=env-server", "HOME=/tmp")
		inst, err := d.DeployCommand(ctx, "cmd-inherit", "test", "c1", "d1", cmd, nil)
		if err != nil {
			t.Fatalf("DeployCommand(inherited env) 失败：%v", err)
		}
		got := fetchChildEnv(t, inst.URL)
		for _, key := range []string{"DAPR_HTTP_PORT", "DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN"} {
			if v, ok := got[key]; ok {
				t.Fatalf("DeployCommand(inherited env) 未剥离宿主 %s=%q", key, v)
			}
		}
		if got["HOME"] != "/tmp" {
			t.Fatalf("显式追加的 HOME=/tmp 应保留，实际 %q", got["HOME"])
		}
	})

	// DeployCommand 路径 3：cmd.Env 显式追加 DAPR_* 应保留。
	t.Run("DeployCommand_ExplicitDapr", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDeployerHelperProcess$")
		cmd.Env = append(os.Environ(), "I3_DEPLOYER_HELPER_MODE=env-server", "DAPR_HTTP_ENDPOINT=http://127.0.0.1:13500")
		inst, err := d.DeployCommand(ctx, "cmd-explicit", "test", "c1", "d1", cmd, nil)
		if err != nil {
			t.Fatalf("DeployCommand(explicit dapr) 失败：%v", err)
		}
		got := fetchChildEnv(t, inst.URL)
		if got["DAPR_HTTP_ENDPOINT"] != "http://127.0.0.1:13500" {
			t.Fatalf("DeployCommand 显式传入的 DAPR_HTTP_ENDPOINT 应保留，实际 %q", got["DAPR_HTTP_ENDPOINT"])
		}
		for _, key := range []string{"DAPR_HTTP_PORT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN"} {
			if v, ok := got[key]; ok {
				t.Fatalf("DeployCommand 未显式传入的宿主 %s=%q 应剥离", key, v)
			}
		}
	})
}

func TestStableRuntimeIDDeterminismIsolationAndDNSCompliance(t *testing.T) {
	dnsLabel := regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	stableFormat := regexp.MustCompile(`^u-[0-9a-f]{12}$`)

	idA1 := StableRuntimeID("ledger-a/", "orders", "test")
	idA2 := StableRuntimeID("ledger-a/", "orders", "test")
	if idA1 == "" || idA1 != idA2 {
		t.Fatalf("相同 (scope, pbc, env) 应生成确定性一致的 RuntimeID：got %q vs %q", idA1, idA2)
	}
	if !dnsLabel.MatchString(idA1) || !stableFormat.MatchString(idA1) || len(idA1) > 63 {
		t.Fatalf("RuntimeID 必须符合 RFC 1123 DNS 子域标签规范与 u-<12hex> 格式：%q", idA1)
	}

	// 环境名大小写规范化：SIT 与 sit 映射到同一稳定域。
	if gotUpper, gotLower := StableRuntimeID("ledger-a/", "orders", "SIT"), StableRuntimeID("ledger-a/", "orders", "sit"); gotUpper != gotLower {
		t.Fatalf("同一环境大小写应归一化为相同 RuntimeID：%q vs %q", gotUpper, gotLower)
	}

	// 不同维度必须严格隔离。
	cases := []struct {
		name string
		a, b string
	}{
		{"不同 env (test vs SIT)", StableRuntimeID("ledger-a/", "orders", "test"), StableRuntimeID("ledger-a/", "orders", "SIT")},
		{"不同 unit", StableRuntimeID("ledger-a/", "orders", "test"), StableRuntimeID("ledger-a/", "billing", "test")},
		{"不同 scope", StableRuntimeID("ledger-a/", "orders", "test"), StableRuntimeID("ledger-b/", "orders", "test")},
		{"默认 scope vs 非空 scope", StableRuntimeID("", "orders", "test"), StableRuntimeID("ledger-a/", "orders", "test")},
		{"分隔符抗碰撞", StableRuntimeID("a|b", "c", "test"), StableRuntimeID("a", "b|c", "test")},
	}
	for _, tc := range cases {
		if tc.a == tc.b {
			t.Fatalf("%s 必须隔离为不同 RuntimeID，实际冲突：%q", tc.name, tc.a)
		}
		if !dnsLabel.MatchString(tc.a) || !dnsLabel.MatchString(tc.b) {
			t.Fatalf("%s 生成了不合规 DNS 标签：%q / %q", tc.name, tc.a, tc.b)
		}
	}
}

func TestDeployStableRuntimeIDAcrossUpgradesAndEnvIsolation(t *testing.T) {
	t.Setenv("LEDGER_PREFIX", "ws-il2a1g/")

	d := New()
	t.Cleanup(d.StopAll)
	ctx := context.Background()

	launch := func(pbc, env, commit, digest string) *Instance {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestDeployerHelperProcess$")
		cmd.Env = append(os.Environ(), "I3_DEPLOYER_HELPER_MODE=env-server")
		inst, err := d.DeployCommand(ctx, pbc, env, commit, digest, cmd, nil)
		if err != nil {
			t.Fatalf("DeployCommand(%s,%s,%s) 失败：%v", pbc, env, commit, err)
		}
		return inst
	}

	v1 := launch("orders", "test", "1.0.1", "sha256:v1")
	v2 := launch("orders", "test", "1.0.2", "sha256:v2")
	sit := launch("orders", "SIT", "1.0.2", "sha256:v2")
	otherUnit := launch("billing", "test", "1.0.1", "sha256:b1")

	if v1.RuntimeID != v2.RuntimeID {
		t.Fatalf("同 (unit, env) 换版本重启后 RuntimeID 必须保持稳定：v1=%q v2=%q", v1.RuntimeID, v2.RuntimeID)
	}
	if v1.RuntimeID != StableRuntimeID("ws-il2a1g/", "orders", "test") {
		t.Fatalf("RuntimeID 应按 LEDGER_PREFIX 确定性生成：got %q", v1.RuntimeID)
	}
	if v1.Commit == v2.Commit || v1.Digest == v2.Digest || v1.URL == v2.URL || v1.PID == v2.PID {
		t.Fatalf("换版本重启应保留各自的实例版本与进程标识：v1=%+v v2=%+v", v1, v2)
	}
	if v1.StartedAt == "" || v2.StartedAt == "" || v1.StartedAt == v2.StartedAt {
		t.Fatalf("换版本重启应记录各自的 StartedAt 以便对账：v1=%q v2=%q", v1.StartedAt, v2.StartedAt)
	}
	if _, err := time.Parse(time.RFC3339Nano, v2.StartedAt); err != nil {
		t.Fatalf("StartedAt 应为合法 RFC3339Nano 时间戳：%q err=%v", v2.StartedAt, err)
	}
	if sit.RuntimeID == v2.RuntimeID {
		t.Fatalf("同单元 test 与 SIT 环境必须隔离为不同 RuntimeID：test=%q sit=%q", v2.RuntimeID, sit.RuntimeID)
	}
	if otherUnit.RuntimeID == v2.RuntimeID {
		t.Fatalf("不同单元必须隔离为不同 RuntimeID：orders=%q billing=%q", v2.RuntimeID, otherUnit.RuntimeID)
	}

	// 不同 Scope 的部署器应对同 (unit, env) 生成不同稳定 RuntimeID。
	d2 := New()
	d2.Scope = "ws-other/"
	if d2.RuntimeIDFor("orders", "test") == v2.RuntimeID {
		t.Fatalf("不同工作区 Scope 必须隔离为不同 RuntimeID：%q", v2.RuntimeID)
	}

	// StopInstance 按 (runtimeID, url) 精确校验：传入旧实例 URL 时不应误停已接管的新实例。
	if d.StopInstance("orders", "test", v1.RuntimeID, v1.URL) {
		t.Fatal("旧实例 URL 不应停止同 RuntimeID 的新版本实例")
	}
	if cur, ok := d.Instance("orders", "test"); !ok || cur.URL != v2.URL {
		t.Fatalf("新版本实例应继续存活：cur=%+v ok=%v", cur, ok)
	}
	if !d.StopInstance("orders", "test", v2.RuntimeID, v2.URL) {
		t.Fatal("匹配 runtimeID 与 URL 的当前实例应被停止")
	}
	if _, ok := d.Instance("orders", "test"); ok {
		t.Fatal("停止后不应再登记")
	}
}
