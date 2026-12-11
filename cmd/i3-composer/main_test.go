package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/bff"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func writeWebIndex(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveWebDir(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeWebIndex(t, "web/dist")
	t.Setenv("WEB_DIR", "")
	if dir, err := resolveWebDir(); err != nil || dir != filepath.Join(cwd, "web", "dist") {
		t.Fatalf("默认目录 = %q, err = %v", dir, err)
	}
	override := t.TempDir()
	writeWebIndex(t, override)
	t.Setenv("WEB_DIR", override)
	if dir, err := resolveWebDir(); err != nil || dir != override {
		t.Fatalf("配置目录 = %q, err = %v", dir, err)
	}
	t.Setenv("WEB_DIR", "missing")
	if _, err := resolveWebDir(); err == nil || !strings.Contains(err.Error(), filepath.Join(cwd, "missing", "index.html")) {
		t.Fatalf("缺少入口时应报告绝对路径，实际 %v", err)
	}
	if err := os.MkdirAll("not-file/index.html", 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WEB_DIR", "not-file")
	if _, err := resolveWebDir(); err == nil || !strings.Contains(err.Error(), "不是普通文件") {
		t.Fatalf("前端入口是目录时应立即拒绝，实际 %v", err)
	}
}

func TestWaitForPubsubWiringRetriesUntilSidecarReady(t *testing.T) {
	calls := make(chan struct{}, 1)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case calls <- struct{}{}:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			fmt.Fprint(w, `{"appConnectionProperties":{"port":8080}}`)
		}
	}))
	defer sidecar.Close()
	server := &bff.Server{LocalPort: 8080, Dapr: dapr.New(sidecar.URL)}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := waitForPubsubWiring(ctx, server); err != nil {
		t.Fatalf("sidecar 稍晚就绪后应通过严格校验：%v", err)
	}
}

func TestRunRejectsMissingWebIndex(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEB_DIR", dir)
	t.Setenv("DAPR_HTTP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("DAPR_GRPC_ENDPOINT", "127.0.0.1:1")
	err := run()
	if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "index.html")) {
		t.Fatalf("应在连接 sidecar 前报告缺少前端入口，实际 %v", err)
	}
}

func TestRunRequiresPubsubAtStartup(t *testing.T) {
	dir := t.TempDir()
	writeWebIndex(t, dir)
	t.Setenv("WEB_DIR", dir)
	t.Setenv("ADDR", "127.0.0.1:8181")
	t.Setenv("DAPR_GRPC_ENDPOINT", "127.0.0.1:1")
	t.Setenv("REQUIRE_PUBSUB", "1")
	cases := []struct {
		name   string
		status int
		detail string
	}{
		{name: "端口不匹配", status: http.StatusOK, detail: "app-port=8080，本实例监听 8181"},
		{name: "无法核对", status: http.StatusServiceUnavailable, detail: "读不到 sidecar 元数据"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1.0/metadata" {
					t.Errorf("校验失败前不应触发其他 sidecar 请求：%s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `{"appConnectionProperties":{"port":8080}}`)
			}))
			defer sidecar.Close()
			t.Setenv("DAPR_HTTP_ENDPOINT", sidecar.URL)
			err := run()
			if err == nil || !strings.Contains(err.Error(), "REQUIRE_PUBSUB=1") || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("应在 workflow 和种子前退出并说明原因，实际 %v", err)
			}
		})
	}
}

func TestConfigureAgentSessionsFromEnvNativeAutoEnable(t *testing.T) {
	// 零试点环境变量时，只要配置了 WorkerModel 即自动启用原生 Super Agent 会话。
	for _, k := range []string{
		"I3_SESSION_INGRESS_SHA256", "I3_SESSION_TRANSCRIPT_DIR",
		"I3_SESSION_DRAFT_REVISION", "I3_SESSION_PROJECT_AUTH_FILE", "I3_SESSION_CLI_PILOT_FILE",
	} {
		t.Setenv(k, "")
	}
	base := t.TempDir()
	webDir := filepath.Join(base, "web")
	writeWebIndex(t, webDir)
	artDir := filepath.Join(base, "artifacts")
	workDir := filepath.Join(base, "work")

	fakeModelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"req-1","model":"demo","choices":[{"finish_reason":"stop","message":{"content":"hello"}}]}`)
	}))
	defer fakeModelSrv.Close()
	model, err := agentexec.NewChatModel(fakeModelSrv.URL, "k", "demo")
	if err != nil {
		t.Fatal(err)
	}
	// 伪 Dapr state store 足够支撑 /api/sessions 测试。
	kv := map[string]string{}
	fakeDapr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.0/state/") {
			key := strings.TrimPrefix(r.URL.Path, "/v1.0/state/statestore/")
			val, ok := kv[key]
			if !ok {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("ETag", "1")
			fmt.Fprint(w, val)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1.0/state/statestore" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer fakeDapr.Close()

	dc := dapr.New(fakeDapr.URL)
	srv := bff.NewServer(store.New(dc, "statestore", ""), dc, bff.NewSessions(nil), "dapr")
	srv.WebDir = webDir
	srv.WorkerModel = model
	if err := configureAgentSessionsFromEnv(srv, "", webDir, artDir, workDir); err != nil {
		t.Fatalf("零试点环境变量应自动启用原生模式，实际报错：%v", err)
	}
	expectedDir := filepath.Join(artDir, ".session-transcripts")
	if info, err := os.Stat(expectedDir); err != nil || !info.IsDir() {
		t.Fatalf("默认原生转录目录应落在持久化制品卷 %s：%v", expectedDir, err)
	}

	// 验证外部受信网关模式校验仍保持不变：配了 I3_SESSION_INGRESS_SHA256 但缺 SESSION_KEY 时拒绝启动。
	t.Setenv("I3_SESSION_INGRESS_SHA256", strings.Repeat("a", 64))
	if err := configureAgentSessionsFromEnv(srv, "", webDir, artDir, workDir); err == nil || !strings.Contains(err.Error(), "SESSION_KEY") {
		t.Fatalf("网关模式缺 SESSION_KEY 应拒绝启动，实际 %v", err)
	}
	// 网关模式即便提供 SESSION_KEY 与修订版本，仍严禁将转录目录放在 artDir 子目录下。
	t.Setenv("I3_SESSION_DRAFT_REVISION", "gw-v1")
	t.Setenv("I3_SESSION_TRANSCRIPT_DIR", expectedDir)
	if err := configureAgentSessionsFromEnv(srv, "persistent-session-key-value", webDir, artDir, workDir); err == nil || !strings.Contains(err.Error(), "分开") {
		t.Fatalf("网关模式应继续拒绝 artDir 下的转录目录，实际 %v", err)
	}
}

func TestConfigureAgentSessionsFromEnvDemoMode(t *testing.T) {
	// 网关模式但没有试点授权文件：直接进入演示模式（#IL26T1）。
	// 配置授权文件后必须退回试点名单，演示模式不再生效。
	base := t.TempDir()
	webDir := filepath.Join(base, "web")
	writeWebIndex(t, webDir)
	artDir := filepath.Join(base, "artifacts")
	transcripts := filepath.Join(base, "transcripts")
	for _, k := range []string{
		"I3_SESSION_PROJECT_AUTH_FILE", "I3_SESSION_CLI_PILOT_FILE",
	} {
		t.Setenv(k, "")
	}
	// 网关模式沿用既有草稿装配，固定版本标识是启动前提（演示部署同样配置）。
	t.Setenv("I3_SESSION_DRAFT_REVISION", "demo-draft-v1")
	t.Setenv("I3_SESSION_TRANSCRIPT_DIR", transcripts)
	t.Setenv("I3_SESSION_INGRESS_SHA256", strings.Repeat("a", 64))

	dc := dapr.New("http://127.0.0.1:1")
	fakeModelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"req-1","model":"demo","choices":[{"finish_reason":"stop","message":{"content":"hello"}}]}`)
	}))
	defer fakeModelSrv.Close()
	model, err := agentexec.NewChatModel(fakeModelSrv.URL, "k", "demo")
	if err != nil {
		t.Fatal(err)
	}
	srv := bff.NewServer(store.New(dc, "statestore", ""), dc, bff.NewSessions(nil), "dapr")
	srv.WebDir = webDir
	srv.WorkerModel = model
	if err := configureAgentSessionsFromEnv(srv, "stable-cookie-key-for-demo", webDir, artDir, t.TempDir()); err != nil {
		t.Fatalf("网关模式缺授权文件应进入演示模式，实际报错：%v", err)
	}
	if !srv.AgentSessionDemoEnabled() {
		t.Fatal("缺授权文件时应启用演示模式")
	}
	if srv.AgentSessionsGatewayEnabled() {
		t.Fatal("演示模式启用后不应再报告可重复进入")
	}

	// 配了授权文件时，启动按试点名单装配，不进入演示模式。
	authFile := filepath.Join(base, "authorization.json")
	if err := os.WriteFile(authFile, []byte(`{"projectId":"pilot","authors":["author-1"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_SESSION_PROJECT_AUTH_FILE", authFile)
	pilot := bff.NewServer(store.New(dc, "statestore", ""), dc, bff.NewSessions(nil), "dapr")
	pilot.WebDir = webDir
	pilot.WorkerModel = model
	if err := configureAgentSessionsFromEnv(pilot, "stable-cookie-key-for-demo", webDir, artDir, t.TempDir()); err != nil {
		t.Fatalf("配置授权文件后的试点装配应成功：%v", err)
	}
	if pilot.AgentSessionDemoEnabled() || pilot.AgentSessionsGatewayEnabled() {
		t.Fatal("试点装配后不应进入或报告演示模式")
	}
}
