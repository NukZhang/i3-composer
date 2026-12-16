package codegen_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/specgen"
)

type rawMockDaprServer struct {
	server *httptest.Server
	mu     sync.Mutex
	stores map[string]map[string][]byte
}

func newRawMockDaprServer(t *testing.T) *rawMockDaprServer {
	t.Helper()
	m := &rawMockDaprServer{
		stores: map[string]map[string][]byte{},
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	return m
}

func (m *rawMockDaprServer) port() string {
	u, err := url.Parse(m.server.URL)
	if err != nil {
		return ""
	}
	return u.Port()
}

func (m *rawMockDaprServer) setRaw(storeName, key string, raw []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stores[storeName] == nil {
		m.stores[storeName] = map[string][]byte{}
	}
	m.stores[storeName][key] = slices.Clone(raw)
}

func (m *rawMockDaprServer) getRaw(storeName, key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.stores[storeName][key]
	if !ok {
		return nil, false
	}
	return slices.Clone(v), true
}

func (m *rawMockDaprServer) handle(w http.ResponseWriter, r *http.Request) {
	const prefix = "/v1.0/state/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	storeName, key, hasKey := strings.Cut(rest, "/")
	if storeName == "" {
		http.Error(w, "missing store name", http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stores[storeName] == nil {
		m.stores[storeName] = map[string][]byte{}
	}
	switch r.Method {
	case http.MethodPost:
		var items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, item := range items {
			m.stores[storeName][item.Key] = slices.Clone(item.Value)
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		if !hasKey || key == "" {
			http.Error(w, "missing key", http.StatusBadRequest)
			return
		}
		val, ok := m.stores[storeName][key]
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(val)
	case http.MethodDelete:
		if !hasKey || key == "" {
			http.Error(w, "missing key", http.StatusBadRequest)
			return
		}
		delete(m.stores[storeName], key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type startedProcess struct {
	cmd    *exec.Cmd
	base   string
	stderr *bytes.Buffer
	done   chan error
}

func startProcessAndWaitListen(t *testing.T, workDir, name string, args []string, extraEnv []string) *startedProcess {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = workDir
	cmd.Env = append(cleanRuntimeEnv(os.Environ()), extraEnv...)
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderrBuf bytes.Buffer
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	addrCh := make(chan string, 1)
	doneCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stderrPipe)
		sent := false
		for scanner.Scan() {
			line := scanner.Text()
			stderrBuf.WriteString(line + "\n")
			if !sent {
				if idx := strings.Index(line, "listen="); idx >= 0 {
					addr := strings.TrimSpace(line[idx+len("listen="):])
					addrCh <- addr
					sent = true
				}
			}
		}
		doneCh <- cmd.Wait()
	}()

	// 启动与停机都按 pollInterval 采样，让短暂调度延迟不直接等于失败。
	// 启动上限同样与被测进程无关，只是「测试判多久没输出 listen= 算失败」。
	limit := waitLimit(t, "I3_TEST_LISTEN_WAIT", defaultListenWait)
	start := time.Now()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case addr := <-addrCh:
			sp := &startedProcess{
				cmd:    cmd,
				base:   "http://" + addr,
				stderr: &stderrBuf,
				done:   doneCh,
			}
			t.Cleanup(func() {
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			})
			waitHealthz(t, sp.base)
			return sp
		case err := <-doneCh:
			t.Fatalf("进程提前退出 err=%v\nstderr:\n%s", err, stderrBuf.String())
			return nil
		case <-ticker.C:
			if time.Since(start) < limit {
				continue
			}
			_ = cmd.Process.Kill()
			t.Fatalf("等待进程输出 listen= 超时：已等待 %s（测试侧上限 %s，可用 I3_TEST_LISTEN_WAIT 调整；进程仍在运行=%s）\nstderr:\n%s",
				time.Since(start).Round(time.Millisecond), limit, aliveDesc(cmd), stderrBuf.String())
			return nil
		}
	}
}

const (
	// 测试侧等待 SIGTERM 退出的默认上限。这个值与被测进程自身的停机预算解耦：
	// 生成的模板仍只给 srv.Shutdown 5s（生产语义不动），这里只决定「测试判多久
	// 没退出算失败」。两者相等时机器一忙就会正好卡在边界上被判死（#IL354J）。
	defaultShutdownWait = 15 * time.Second
	// 测试侧等待进程输出 listen= 的默认上限。原值 10s 在四路 go test 并发时也不够：
	// 生成模块本身要编译，进程启动前的排队全算在这 10s 里。
	defaultListenWait = 30 * time.Second
	// 轮询间隔。按固定间隔采样进程是否已退出，让短暂的调度延迟不再直接等于失败。
	pollInterval = 100 * time.Millisecond
	// 环境变量允许的上下限：低于 1s 会把断言变空，高于 10min 只会让 CI 白等。
	minWaitLimit = time.Second
	maxWaitLimit = 10 * time.Minute
)

// parseWaitDuration 把等待上限环境变量的文本解析成时长（time.ParseDuration 语法，
// 如 20s、1m）。空串用默认值；解析失败或越界返回 error 而不是静默回退——静默回退
// 会让「以为放宽了、实际没放宽」的配置错误原样退回成偶发误红。
func parseWaitDuration(envName, raw string, def time.Duration) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q 无法解析为时长（期望如 20s、1m）: %w", envName, raw, err)
	}
	if d < minWaitLimit || d > maxWaitLimit {
		return 0, fmt.Errorf("%s=%s 超出允许范围 [%s, %s]", envName, d, minWaitLimit, maxWaitLimit)
	}
	return d, nil
}

func waitLimit(t *testing.T, envName string, def time.Duration) time.Duration {
	t.Helper()
	d, err := parseWaitDuration(envName, os.Getenv(envName), def)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// aliveDesc 用 signal 0 探活给出人性化描述：能送达说明进程还在，ESRCH / 已收尸说明
// 已退出。仅用于失败信息取证（区分「真卡死」与「机器太慢」），不参与判定。
func aliveDesc(cmd *exec.Cmd) string {
	if cmd.Process == nil {
		return "未知（进程句柄已释放）"
	}
	if cmd.Process.Signal(syscall.Signal(0)) == nil {
		return "是（signal 0 仍可送达）"
	}
	return "否（signal 0 已不可达，进程已退出但结果未送达）"
}

func (p *startedProcess) stopWithSIGTERM(t *testing.T) {
	t.Helper()
	limit := waitLimit(t, "I3_TEST_SHUTDOWN_WAIT", defaultShutdownWait)
	start := time.Now()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("发送 SIGTERM 失败: %v", err)
	}
	// 保留 p.done（由 cmd.Wait 的 goroutine 送入）这个结构，只把原来一次
	// time.After 改成按 pollInterval 采样的 select 循环。
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-p.done:
			if err != nil {
				t.Fatalf("SIGTERM 优雅停机应以 0 退出，实际 err=%v（等待 %s）\nstderr:\n%s",
					err, time.Since(start).Round(time.Millisecond), p.stderr.String())
			}
			return
		case <-ticker.C:
			if time.Since(start) < limit {
				continue
			}
			// 临门一脚再非阻塞读一次 p.done：刚好在采样点之后退出，不该判超时。
			select {
			case err := <-p.done:
				if err != nil {
					t.Fatalf("SIGTERM 优雅停机应以 0 退出，实际 err=%v（等待 %s）\nstderr:\n%s",
						err, time.Since(start).Round(time.Millisecond), p.stderr.String())
				}
				return
			default:
			}
			alive := aliveDesc(p.cmd)
			if ps := p.cmd.ProcessState; ps != nil {
				alive += "；ProcessState=" + ps.String()
			}
			_ = p.cmd.Process.Kill()
			t.Fatalf("SIGTERM 优雅停机等待 %s 后仍未退出（测试侧上限 %s，可用 I3_TEST_SHUTDOWN_WAIT 调整；进程仍在运行=%s）\nstderr:\n%s",
				time.Since(start).Round(time.Millisecond), limit, alive, p.stderr.String())
		}
	}
}

func TestShutdownWaitLimitParsing(t *testing.T) {
	cases := []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: defaultShutdownWait},
		{raw: "  ", want: defaultShutdownWait},
		{raw: "20s", want: 20 * time.Second},
		{raw: "1m", want: time.Minute},
		{raw: "500ms", wantErr: true}, // 低于下限会把断言变空
		{raw: "20m", wantErr: true},   // 高于上限只会让 CI 白等
		{raw: "abc", wantErr: true},   // 解析失败要明确报错，不能静默回退
		{raw: "5", wantErr: true},     // 缺单位不算合法时长
	}
	for _, c := range cases {
		got, err := parseWaitDuration("I3_TEST_SHUTDOWN_WAIT", c.raw, defaultShutdownWait)
		if c.wantErr {
			if err == nil {
				t.Fatalf("I3_TEST_SHUTDOWN_WAIT=%q 应报错，实际得到 %s", c.raw, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Fatalf("I3_TEST_SHUTDOWN_WAIT=%q 期望 %s，实际 got=%s err=%v", c.raw, c.want, got, err)
		}
	}
}

func cleanRuntimeEnv(env []string) []string {
	drop := map[string]bool{
		"ADDR":               true,
		"ENV":                true,
		"COMMIT":             true,
		"ARTIFACT_DIR":       true,
		"I3_SPEC_DATA_DIR":   true,
		"I3_DATA_DIR":        true,
		"I3_UNIT_ID":         true,
		"DAPR_HTTP_PORT":     true,
		"DAPR_HTTP_ENDPOINT": true,
		"DAPR_STATE_STORE":   true,
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			out = append(out, kv)
		}
	}
	return out
}

func waitHealthz(t *testing.T, base string) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("健康检查未就绪: %s/healthz", base)
}

func httpJSON(t *testing.T, method, targetURL, body string, wantStatus int) []byte {
	t.Helper()
	req, err := http.NewRequest(method, targetURL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s 返回 %d，期望 %d，body=%s", method, targetURL, resp.StatusCode, wantStatus, string(data))
	}
	return data
}

func il29wnVisitorSpec() domain.ServiceSpec {
	required, optional := true, false
	return domain.ServiceSpec{
		Entity: "访客通行申请",
		Fields: []domain.SpecField{
			{Name: "visitor", Label: "访客", Kind: "text", Required: &required},
			{Name: "kind", Label: "通行类型", Kind: "enum", Required: &required, Values: []string{"访客"}},
			{Name: "note", Label: "备注", Kind: "text", Required: &optional},
		},
		Scenarios: []domain.SpecScenario{
			{ID: "AC-01", Title: "登记", Given: "访客提交", When: "合法类型", Then: "登记成功", Action: "register", Input: map[string]string{"visitor": "甲", "kind": "访客"}, ExpectedStatus: http.StatusCreated},
			{ID: "AC-02", Title: "拒绝", Given: "访客提交", When: "非法类型", Then: "返回400", Action: "register", Input: map[string]string{"visitor": "乙", "kind": "禁用"}, ExpectedStatus: http.StatusBadRequest},
			{ID: "AC-03", Title: "查询", Given: "已登记", When: "按编号查", Then: "读回字段", Action: "lookup", LookupExisting: &required, Input: map[string]string{"visitor": "丙", "kind": "访客"}, ExpectedStatus: http.StatusOK},
			{ID: "AC-04", Title: "查无", Given: "未登记", When: "按编号查", Then: "返回404", Action: "lookup", LookupExisting: &optional, Input: map[string]string{"visitor": "丁", "kind": "访客"}, ExpectedStatus: http.StatusNotFound},
		},
	}
}

func materializeSpecFiles(t *testing.T, generated map[string]string) string {
	t.Helper()
	files := make([]builder.File, 0, len(generated))
	for p, c := range generated {
		files = append(files, builder.File{Path: p, Content: c})
	}
	dir := t.TempDir()
	if err := builder.Materialize(dir, files); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGoTemplateFileToDaprMigrationFailClosedAndGracefulStop(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境未安装 go")
	}

	files, err := specgen.Files(il29wnVisitorSpec(), domain.GoLayeredV1)
	if err != nil {
		t.Fatal(err)
	}
	if check := domain.CheckGoStructure(files); len(check.Failures) != 0 {
		t.Fatalf("升级后的 Go 模板未通过结构检查: %v", check.Failures)
	}

	// 1) 在生成的模块内执行 MigrateState 演进与 Fail-Closed 单测。
	withMigrateTest := maps.Clone(files)
	withMigrateTest["internal/daprstore/migrate_test.go"] = `package daprstore

import (
	"testing"

	"i3/specservice/internal/filestore"
)

func TestSchemaVersionMigrationHooks(t *testing.T) {
	v1, err := MigrateState(map[string]any{"id": "00000000000000000000000000000001"}, 0, CurrentSchemaVersion)
	if err != nil || v1["schemaVersion"] != CurrentSchemaVersion || v1["fields"] == nil {
		t.Fatalf("daprstore v0->v1 迁移失败: got=%+v err=%v", v1, err)
	}
	if _, err := MigrateState(map[string]any{"id": "00000000000000000000000000000001"}, CurrentSchemaVersion+1, CurrentSchemaVersion); err == nil {
		t.Fatal("daprstore 遇到未来版本应 Fail-Closed 拒绝")
	}
	fv1, err := filestore.MigrateState(map[string]any{"id": "00000000000000000000000000000002"}, 0, filestore.CurrentSchemaVersion)
	if err != nil || fv1["schemaVersion"] != filestore.CurrentSchemaVersion || fv1["fields"] == nil {
		t.Fatalf("filestore v0->v1 迁移失败: got=%+v err=%v", fv1, err)
	}
	if _, err := filestore.MigrateState(map[string]any{"id": "00000000000000000000000000000002"}, filestore.CurrentSchemaVersion+2, filestore.CurrentSchemaVersion); err == nil {
		t.Fatal("filestore 遇到未来版本应 Fail-Closed 拒绝")
	}
}
`
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	testDir := materializeSpecFiles(t, withMigrateTest)
	testRes, err := builder.Test(ctx, testDir)
	if err != nil || !slices.Contains(testRes.Passed, "TestSchemaVersionMigrationHooks") {
		t.Fatalf("Go 模板迁移钩子测试失败: err=%v\n%s", err, testRes.Output)
	}

	buildDir := materializeSpecFiles(t, files)
	built, err := builder.BuildPackage(ctx, buildDir, "./cmd/service")
	if err != nil {
		t.Fatal(err)
	}

	// 2) I3_DATA_DIR 次优先级与 SIGTERM 优雅停机 + bootstrap_meta.json 落盘。
	t.Run("I3DataDirAndGracefulStop", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "i3-data")
		proc := startProcessAndWaitListen(t, t.TempDir(), built.Binary, nil, []string{
			"ADDR=127.0.0.1:0",
			"I3_DATA_DIR=" + dataDir,
		})
		body := httpJSON(t, http.MethodPost, proc.base+"/records", `{"visitor":"陈一","kind":"访客"}`, http.StatusCreated)
		var rec struct {
			ID     string            `json:"id"`
			Fields map[string]string `json:"fields"`
		}
		if err := json.Unmarshal(body, &rec); err != nil || rec.ID == "" {
			t.Fatalf("登记返回异常: %s err=%v", body, err)
		}
		proc.stopWithSIGTERM(t)

		metaBytes, err := os.ReadFile(filepath.Join(dataDir, "bootstrap_meta.json"))
		if err != nil {
			t.Fatalf("应写入 bootstrap_meta.json: %v", err)
		}
		var meta struct {
			SchemaVersion int  `json:"schemaVersion"`
			Seeded        bool `json:"seeded"`
		}
		if err := json.Unmarshal(metaBytes, &meta); err != nil || meta.SchemaVersion != 1 || !meta.Seeded {
			t.Fatalf("bootstrap_meta.json 内容不符: %s", metaBytes)
		}
		recBytes, err := os.ReadFile(filepath.Join(dataDir, rec.ID+".json"))
		if err != nil || !strings.Contains(string(recBytes), `"schemaVersion":1`) {
			t.Fatalf("记录文件应包含 schemaVersion=1: %s err=%v", recBytes, err)
		}
	})

	// 3) 一次性 file -> dapr 自动迁移 + .migrated.<ts> 留痕 + 重启幂等 + SIGTERM 优雅停机。
	t.Run("FileToDaprMigrationAndRestartIdempotency", func(t *testing.T) {
		mock := newRawMockDaprServer(t)
		legacyDir := filepath.Join(t.TempDir(), "legacy-data")
		if err := os.MkdirAll(legacyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		id1 := "11111111111111111111111111111111"
		id2 := "22222222222222222222222222222222"
		id3 := "33333333333333333333333333333333"
		raw1 := `{"id":"` + id1 + `","fields":{"visitor":"老张","kind":"访客"}}`
		raw2 := `{"records":[{"id":"` + id2 + `","fields":{"visitor":"老李","kind":"访客"}}]}`
		if err := os.WriteFile(filepath.Join(legacyDir, id1+".json"), []byte(raw1), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(legacyDir, "records.json"), []byte(raw2), 0o600); err != nil {
			t.Fatal(err)
		}

		env := []string{
			"ADDR=127.0.0.1:0",
			"DAPR_HTTP_PORT=" + mock.port(),
			"DAPR_STATE_STORE=statestore",
			"I3_SPEC_DATA_DIR=" + legacyDir,
			"I3_UNIT_ID=visitor-go",
		}
		proc := startProcessAndWaitListen(t, t.TempDir(), built.Binary, nil, env)

		got1 := httpJSON(t, http.MethodGet, proc.base+"/records/"+id1, "", http.StatusOK)
		if !strings.Contains(string(got1), "老张") {
			t.Fatalf("未从 Dapr 读回迁移记录 id1: %s", got1)
		}
		got2 := httpJSON(t, http.MethodGet, proc.base+"/records/"+id2, "", http.StatusOK)
		if !strings.Contains(string(got2), "老李") {
			t.Fatalf("未从 Dapr 读回 records.json 迁移记录 id2: %s", got2)
		}
		proc.stopWithSIGTERM(t)

		// 校验独立哨兵键内容与 schemaVersion。
		metaRaw, ok := mock.getRaw("statestore", "visitor-go:bootstrap_meta")
		if !ok {
			t.Fatal("Dapr 中缺少独立哨兵键 visitor-go:bootstrap_meta")
		}
		var meta struct {
			SchemaVersion int    `json:"schemaVersion"`
			Seeded        bool   `json:"seeded"`
			MigratedFrom  string `json:"migratedFrom"`
			MigratedAt    string `json:"migratedAt"`
		}
		if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.SchemaVersion != 1 || !meta.Seeded || meta.MigratedFrom != "file" || meta.MigratedAt == "" {
			t.Fatalf("哨兵内容不符合契约: %s err=%v", metaRaw, err)
		}

		// 校验旧文件均被重命名为 .migrated.<ts> 且原路径已移除。
		if _, err := os.Stat(filepath.Join(legacyDir, id1+".json")); !os.IsNotExist(err) {
			t.Fatalf("旧记录文件应已重命名留痕: err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(legacyDir, "records.json")); !os.IsNotExist(err) {
			t.Fatalf("旧 records.json 应已重命名留痕: err=%v", err)
		}
		matches1, _ := filepath.Glob(filepath.Join(legacyDir, id1+".json.migrated.*"))
		matches2, _ := filepath.Glob(filepath.Join(legacyDir, "records.json.migrated.*"))
		if len(matches1) != 1 || len(matches2) != 1 {
			t.Fatalf("期望生成 1 份 .migrated.<ts> 备份，实际 matches1=%v matches2=%v", matches1, matches2)
		}

		// 重启幂等：再次放入新的本地文件 id3.json，因为已有哨兵，绝不能重复触发迁移。
		decoyPath := filepath.Join(legacyDir, id3+".json")
		if err := os.WriteFile(decoyPath, []byte(`{"id":"`+id3+`","fields":{"visitor":"诱饵","kind":"访客"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		proc2 := startProcessAndWaitListen(t, t.TempDir(), built.Binary, nil, env)
		httpJSON(t, http.MethodGet, proc2.base+"/records/"+id1, "", http.StatusOK)
		httpJSON(t, http.MethodGet, proc2.base+"/records/"+id3, "", http.StatusNotFound)
		proc2.stopWithSIGTERM(t)
		if _, err := os.Stat(decoyPath); err != nil {
			t.Fatalf("已有哨兵时重启不应重复迁移或重命名 decoy 文件: %v", err)
		}
	})

	// 4) Fail-Closed：损坏 JSON 拒绝启动且绝不清空覆写（覆盖本地文件、迁移源、Dapr 哨兵）。
	t.Run("FailClosedOnCorruptedJSON", func(t *testing.T) {
		// 4a) 本地文件损坏
		corruptDir := filepath.Join(t.TempDir(), "corrupt-local")
		if err := os.MkdirAll(corruptDir, 0o700); err != nil {
			t.Fatal(err)
		}
		badFile := filepath.Join(corruptDir, "44444444444444444444444444444444.json")
		if err := os.WriteFile(badFile, []byte("{corrupted-json"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, built.Binary)
		cmd.Env = append(cleanRuntimeEnv(os.Environ()), "I3_SPEC_DATA_DIR="+corruptDir)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("本地 JSON 损坏时应 Fail-Closed 拒绝启动\n%s", out)
		}
		after, readErr := os.ReadFile(badFile)
		if readErr != nil || string(after) != "{corrupted-json" {
			t.Fatalf("Fail-Closed 严禁清空或覆写损坏文件: got=%q err=%v", after, readErr)
		}

		// 4b) file->dapr 迁移遇到损坏 state.json：拒绝启动、不重命名、不写哨兵
		mock := newRawMockDaprServer(t)
		badLegacy := filepath.Join(t.TempDir(), "bad-legacy")
		if err := os.MkdirAll(badLegacy, 0o700); err != nil {
			t.Fatal(err)
		}
		badState := filepath.Join(badLegacy, "state.json")
		if err := os.WriteFile(badState, []byte("{broken-state"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd2 := exec.CommandContext(ctx, built.Binary)
		cmd2.Env = append(cleanRuntimeEnv(os.Environ()),
			"DAPR_HTTP_PORT="+mock.port(),
			"DAPR_STATE_STORE=statestore",
			"I3_SPEC_DATA_DIR="+badLegacy,
			"I3_UNIT_ID=bad-migrate",
		)
		if out2, err2 := cmd2.CombinedOutput(); err2 == nil {
			t.Fatalf("迁移源 JSON 损坏应 Fail-Closed 拒绝启动\n%s", out2)
		}
		if _, statErr := os.Stat(badState); statErr != nil {
			t.Fatalf("迁移失败时严禁重命名或删除旧文件: %v", statErr)
		}
		if _, hasMeta := mock.getRaw("statestore", "bad-migrate:bootstrap_meta"); hasMeta {
			t.Fatal("迁移失败时严禁写入 bootstrap 哨兵")
		}

		// 4c) Dapr 哨兵键本身损坏：拒绝启动且保留原值不覆写
		mock.setRaw("statestore", "broken-dapr:bootstrap_meta", []byte("{not-json"))
		cmd3 := exec.CommandContext(ctx, built.Binary)
		cmd3.Env = append(cleanRuntimeEnv(os.Environ()),
			"DAPR_HTTP_PORT="+mock.port(),
			"DAPR_STATE_STORE=statestore",
			"I3_UNIT_ID=broken-dapr",
		)
		if out3, err3 := cmd3.CombinedOutput(); err3 == nil {
			t.Fatalf("Dapr 哨兵损坏时应 Fail-Closed 拒绝启动\n%s", out3)
		}
		stillRaw, ok := mock.getRaw("statestore", "broken-dapr:bootstrap_meta")
		if !ok || string(stillRaw) != "{not-json" {
			t.Fatalf("Fail-Closed 不应覆写损坏的 Dapr 哨兵: ok=%v raw=%q", ok, stillRaw)
		}
	})
}

func TestTypeScriptTemplateMigrationFailClosedAndGracefulStop(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("当前环境未安装 node")
	}

	files, err := specgen.Files(il29wnVisitorSpec(), domain.NodeLayeredV1)
	if err != nil {
		t.Fatal(err)
	}
	dir := materializeSpecFiles(t, files)

	// 写入公共 ESM 解析钩子，允许宿主机 Node 直接运行 TS 源码（含 src/main.ts）。
	hookPath := filepath.Join(dir, "ts_hook.mjs")
	hookCode := `import { existsSync } from 'node:fs';
import { registerHooks } from 'node:module';
import { fileURLToPath } from 'node:url';

registerHooks({
  resolve(specifier, context, nextResolve) {
    if ((specifier.startsWith('./') || specifier.startsWith('../')) && specifier.endsWith('.js') && context.parentURL) {
      const candidate = new URL(specifier.replace(/\.js$/, '.ts'), context.parentURL);
      if (existsSync(fileURLToPath(candidate))) {
        return { url: candidate.href, shortCircuit: true };
      }
    }
    return nextResolve(specifier, context);
  },
});
`
	if err := os.WriteFile(hookPath, []byte(hookCode), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) 验证 TS 模板的 file->dapr 一次性迁移、.migrated.<ts> 留痕、重启幂等、schemaVersion 与 Fail-Closed。
	t.Run("MigrationAndFailClosed", func(t *testing.T) {
		mock := newRawMockDaprServer(t)
		legacyDir := filepath.Join(t.TempDir(), "ts-legacy")
		if err := os.MkdirAll(legacyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		id1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		id2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		id3 := "cccccccccccccccccccccccccccccccc"
		if err := os.WriteFile(filepath.Join(legacyDir, id1+".json"), []byte(`{"id":"`+id1+`","fields":{"visitor":"TS甲","kind":"访客"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(legacyDir, "state.json"), []byte(`{"records":[{"id":"`+id2+`","fields":{"visitor":"TS乙","kind":"访客"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}

		corruptLocalDir := filepath.Join(t.TempDir(), "ts-corrupt-local")
		if err := os.MkdirAll(corruptLocalDir, 0o700); err != nil {
			t.Fatal(err)
		}
		badLocalFile := filepath.Join(corruptLocalDir, "dddddddddddddddddddddddddddddddd.json")
		if err := os.WriteFile(badLocalFile, []byte("{corrupt-ts"), 0o600); err != nil {
			t.Fatal(err)
		}

		corruptLegacyDir := filepath.Join(t.TempDir(), "ts-corrupt-legacy")
		if err := os.MkdirAll(corruptLegacyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corruptLegacyDir, "state.json"), []byte("{corrupt-legacy"), 0o600); err != nil {
			t.Fatal(err)
		}

		mock.setRaw("corruptstore", "ts-corrupt:bootstrap_meta", []byte("{broken-meta"))

		runnerPath := filepath.Join(dir, "verify_il29wn.mjs")
		runnerCode := `import assert from 'node:assert/strict';
import { readdir, readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const daprMod = await import(pathToFileURL(join(process.cwd(), 'src/daprstore/store.ts')).href);
const fileMod = await import(pathToFileURL(join(process.cwd(), 'src/filestore/store.ts')).href);

// 1) migrateState v0->v1 与高版本 Fail-Closed
const m1 = daprMod.migrateState({ id: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' }, 0, daprMod.CURRENT_SCHEMA_VERSION);
assert.equal(m1.schemaVersion, 1);
assert.deepEqual(m1.fields, {});
assert.throws(() => daprMod.migrateState({ id: 'x' }, 99, 1), /不兼容/);

// 2) 一次性 file -> dapr 自动迁移
const legacyDir = process.env.TEST_LEGACY_DIR;
const repo1 = await fileMod.FileRepository.open(legacyDir);
assert.ok(repo1 instanceof daprMod.DaprRepository);
const got1 = await repo1.find('` + id1 + `');
const got2 = await repo1.find('` + id2 + `');
assert.equal(got1?.fields.visitor, 'TS甲');
assert.equal(got2?.fields.visitor, 'TS乙');

const entriesAfter = await readdir(legacyDir);
assert.ok(!entriesAfter.includes('` + id1 + `.json'));
assert.ok(!entriesAfter.includes('state.json'));
assert.ok(entriesAfter.some(n => n.startsWith('` + id1 + `.json.migrated.')));
assert.ok(entriesAfter.some(n => n.startsWith('state.json.migrated.')));

// 3) 重启幂等：放入新的本地 decoy 文件后，不应重复迁移
const decoy = join(legacyDir, '` + id3 + `.json');
await writeFile(decoy, JSON.stringify({ id: '` + id3 + `', fields: { visitor: '诱饵', kind: '访客' } }));
const repo2 = await fileMod.FileRepository.open(legacyDir);
assert.equal(await repo2.find('` + id3 + `'), undefined);
assert.equal((await repo2.find('` + id1 + `'))?.fields.visitor, 'TS甲');
const entriesAfter2 = await readdir(legacyDir);
assert.ok(entriesAfter2.includes('` + id3 + `.json'));

// 4) Fail-Closed：损坏的本地迁移源拒绝迁移且保留原文件
process.env.DAPR_STATE_STORE = 'emptystore';
process.env.I3_UNIT_ID = 'ts-bad-legacy';
await assert.rejects(() => fileMod.FileRepository.open(process.env.TEST_CORRUPT_LEGACY_DIR), /Fail-Closed|解析/);
assert.equal(await readFile(join(process.env.TEST_CORRUPT_LEGACY_DIR, 'state.json'), 'utf8'), '{corrupt-legacy');

// 5) Fail-Closed：损坏的 Dapr 哨兵键拒绝启动
process.env.DAPR_STATE_STORE = 'corruptstore';
process.env.I3_UNIT_ID = 'ts-corrupt';
await assert.rejects(() => fileMod.FileRepository.open(''), /Fail-Closed|解析/);

// 6) Fail-Closed：本地 FileRepository 遇到损坏 JSON 拒绝启动且不清空
delete process.env.DAPR_HTTP_PORT;
delete process.env.DAPR_HTTP_ENDPOINT;
await assert.rejects(() => fileMod.FileRepository.openLocal(process.env.TEST_CORRUPT_LOCAL_DIR), /Fail-Closed|解析/);
assert.equal(await readFile(join(process.env.TEST_CORRUPT_LOCAL_DIR, 'dddddddddddddddddddddddddddddddd.json'), 'utf8'), '{corrupt-ts');

console.log('TS_IL29WN_OK');
`
		if err := os.WriteFile(runnerPath, []byte(runnerCode), 0o600); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, nodeBin, "--import", hookPath, runnerPath)
		cmd.Dir = dir
		cmd.Env = append(cleanRuntimeEnv(os.Environ()),
			"DAPR_HTTP_PORT="+mock.port(),
			"DAPR_STATE_STORE=statestore",
			"I3_UNIT_ID=ts-unit",
			"TEST_LEGACY_DIR="+legacyDir,
			"TEST_CORRUPT_LOCAL_DIR="+corruptLocalDir,
			"TEST_CORRUPT_LEGACY_DIR="+corruptLegacyDir,
		)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "TS_IL29WN_OK") {
			t.Fatalf("TypeScript 迁移与 Fail-Closed 验证失败: err=%v\n%s", err, out)
		}

		metaRaw, ok := mock.getRaw("statestore", "ts-unit:bootstrap_meta")
		if !ok {
			t.Fatal("TypeScript 迁移后缺少 ts-unit:bootstrap_meta 哨兵")
		}
		var meta struct {
			SchemaVersion int    `json:"schemaVersion"`
			Seeded        bool   `json:"seeded"`
			MigratedFrom  string `json:"migratedFrom"`
			MigratedAt    string `json:"migratedAt"`
		}
		if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.SchemaVersion != 1 || !meta.Seeded || meta.MigratedFrom != "file" || meta.MigratedAt == "" {
			t.Fatalf("TS 哨兵内容不符合契约: %s err=%v", metaRaw, err)
		}
		if _, exists := mock.getRaw("emptystore", "ts-bad-legacy:bootstrap_meta"); exists {
			t.Fatal("TS 迁移失败时不应写入哨兵")
		}
	})

	// 2) 验证 TS src/main.ts 支持 I3_DATA_DIR 与 SIGTERM 5s 内优雅退出。
	t.Run("MainGracefulStopAndI3DataDir", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "ts-main-data")
		proc := startProcessAndWaitListen(t, dir, nodeBin, []string{"--import", hookPath, "src/main.ts"}, []string{
			"ADDR=127.0.0.1:0",
			"I3_DATA_DIR=" + dataDir,
		})
		body := httpJSON(t, http.MethodPost, proc.base+"/records", `{"visitor":"周八","kind":"访客"}`, http.StatusCreated)
		var rec struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &rec); err != nil || rec.ID == "" {
			t.Fatalf("TS 服务登记失败: %s err=%v", body, err)
		}
		got := httpJSON(t, http.MethodGet, proc.base+"/records/"+rec.ID, "", http.StatusOK)
		if !strings.Contains(string(got), "周八") {
			t.Fatalf("TS 服务查询失败: %s", got)
		}
		proc.stopWithSIGTERM(t)

		metaBytes, err := os.ReadFile(filepath.Join(dataDir, "bootstrap_meta.json"))
		if err != nil || !strings.Contains(string(metaBytes), `"schemaVersion":1`) {
			t.Fatalf("TS main.ts 应在 I3_DATA_DIR 写入 bootstrap_meta.json: %s err=%v", metaBytes, err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, rec.ID+".json")); err != nil {
			t.Fatalf("TS main.ts 应在 I3_DATA_DIR 持久化记录文件: %v", err)
		}
	})
}

func TestMaterialInboundBinaryUsesSpecDataDirAndGracefulStop(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境未安装 go")
	}
	spec := codegen.Spec{
		UnitID:   "inbound-il29wn",
		UnitName: "材料入库",
		Kind:     "pbc",
		Profile:  domain.ProfileMaterialInbound,
	}
	modDir := t.TempDir()
	for _, f := range codegen.Files(spec) {
		p := filepath.Join(modDir, f.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f.Content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	bin := filepath.Join(modDir, "material-inbound.bin")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", bin, ".")
	buildCmd.Dir = modDir
	buildCmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 materialinbound 失败: %v\n%s", err, out)
	}

	specDataDir := filepath.Join(t.TempDir(), "spec-inbound-data")
	artDir := filepath.Join(t.TempDir(), "unused-artifact-dir")
	env := []string{
		"ADDR=127.0.0.1:0",
		"ENV=sit",
		"COMMIT=v1",
		"I3_SPEC_DATA_DIR=" + specDataDir,
		"ARTIFACT_DIR=" + artDir,
	}
	proc := startProcessAndWaitListen(t, t.TempDir(), bin, nil, env)
	httpJSON(t, http.MethodPost, proc.base+"/api/inbounds",
		`{"requestId":"inbound-il29wn-01","type":"RKT-01","sourceNo":"CG-TEST-001","materialCode":"MAT-STEEL","warehouseId":"WH-01","quantity":"20.000","unit":"吨"}`,
		http.StatusCreated)
	proc.stopWithSIGTERM(t)

	if _, err := os.Stat(filepath.Join(specDataDir, "receipts.json")); err != nil {
		t.Fatalf("materialinbound 应优先持久化到 I3_SPEC_DATA_DIR/receipts.json: %v", err)
	}
	if _, err := os.Stat(artDir); !os.IsNotExist(err) {
		t.Fatalf("配置 I3_SPEC_DATA_DIR 时不应写入 ARTIFACT_DIR: err=%v", err)
	}

	// 换 COMMIT=v2 重启，确认同一 I3_SPEC_DATA_DIR 完整恢复既有台账。
	envV2 := []string{
		"ADDR=127.0.0.1:0",
		"ENV=sit",
		"COMMIT=v2",
		"I3_SPEC_DATA_DIR=" + specDataDir,
		"ARTIFACT_DIR=" + artDir,
	}
	proc2 := startProcessAndWaitListen(t, t.TempDir(), bin, nil, envV2)
	opts := httpJSON(t, http.MethodGet, proc2.base+"/api/options", "", http.StatusOK)
	if !strings.Contains(string(opts), `"receiptCount":1`) || !strings.Contains(string(opts), `"remainingQty":"100.000"`) {
		t.Fatalf("升级重启后未恢复入库台账: %s", opts)
	}
	proc2.stopWithSIGTERM(t)
}

func TestTermsTemplateAtomicPersistenceRestartFailClosedAndGracefulStop(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境未安装 go")
	}
	spec := codegen.Spec{
		UnitID:      "fee",
		UnitName:    "收费缴费",
		Kind:        "pbc",
		Title:       "批量生成缴费单",
		Change:      "feature",
		At:          "12-12 10:00",
		DemoBilling: true,
	}
	modDir := t.TempDir()
	for _, f := range codegen.Files(spec) {
		p := filepath.Join(modDir, f.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f.Content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	bin := filepath.Join(modDir, "terms-fee.bin")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", bin, ".")
	buildCmd.Dir = modDir
	buildCmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 terms_tmpl 服务失败: %v\n%s", err, out)
	}

	// 1) I3_SPEC_DATA_DIR 原子落盘 + SIGTERM 优雅停机 + 重启恢复历史记录与幂等键。
	dataDir := filepath.Join(t.TempDir(), "terms-spec-data")
	env := []string{
		"ADDR=127.0.0.1:0",
		"I3_SPEC_DATA_DIR=" + dataDir,
	}
	proc := startProcessAndWaitListen(t, t.TempDir(), bin, nil, env)
	genResp := httpJSON(t, http.MethodPost, proc.base+"/api/invoices/generate",
		`{"key":"batch-2026-12","account":"ACC-88","count":2}`, http.StatusOK)
	if !strings.Contains(string(genResp), `"created":true`) || !strings.Contains(string(genResp), `"generated":2`) {
		t.Fatalf("首次生成响应异常: %s", genResp)
	}
	proc.stopWithSIGTERM(t)

	statePath := filepath.Join(dataDir, "terms-state.json")
	stateRaw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("应原子写入 terms-state.json: %v", err)
	}
	if !strings.Contains(string(stateRaw), `"schemaVersion":1`) || !strings.Contains(string(stateRaw), "ACC-88") {
		t.Fatalf("terms-state.json 内容不符合契约: %s", stateRaw)
	}

	proc2 := startProcessAndWaitListen(t, t.TempDir(), bin, nil, env)
	listResp := httpJSON(t, http.MethodGet, proc2.base+"/api/invoices", "", http.StatusOK)
	if !strings.Contains(string(listResp), "ACC-88") {
		t.Fatalf("重启后未恢复历史记录: %s", listResp)
	}
	statsResp := httpJSON(t, http.MethodGet, proc2.base+"/api/invoices/stats", "", http.StatusOK)
	if !strings.Contains(string(statsResp), `"count":2`) {
		t.Fatalf("重启后统计条数应为 2: %s", statsResp)
	}
	retryResp := httpJSON(t, http.MethodPost, proc2.base+"/api/invoices/generate",
		`{"key":"batch-2026-12","account":"ACC-88","count":2}`, http.StatusOK)
	if !strings.Contains(string(retryResp), `"created":false`) {
		t.Fatalf("重启后同幂等键重复提交不应再次入账: %s", retryResp)
	}
	proc2.stopWithSIGTERM(t)

	// 2) Fail-Closed：损坏 terms-state.json 拒绝启动且保留原损坏文件。
	if err := os.WriteFile(statePath, []byte("{broken-terms"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmdFail := exec.CommandContext(ctx, bin)
	cmdFail.Env = append(cleanRuntimeEnv(os.Environ()), "ADDR=127.0.0.1:0", "I3_SPEC_DATA_DIR="+dataDir)
	if out, err := cmdFail.CombinedOutput(); err == nil {
		t.Fatalf("terms-state.json 损坏时应 Fail-Closed 拒绝启动\n%s", out)
	}
	afterCorrupt, err := os.ReadFile(statePath)
	if err != nil || string(afterCorrupt) != "{broken-terms" {
		t.Fatalf("Fail-Closed 不应覆写损坏的 terms-state.json: got=%q err=%v", afterCorrupt, err)
	}

	// 3) I3_DATA_DIR 次优先级与未配置目录时优雅兼容内存模式。
	altDir := filepath.Join(t.TempDir(), "terms-i3-data")
	proc3 := startProcessAndWaitListen(t, t.TempDir(), bin, nil, []string{
		"ADDR=127.0.0.1:0",
		"I3_DATA_DIR=" + altDir,
	})
	httpJSON(t, http.MethodPost, proc3.base+"/api/invoices/generate",
		`{"key":"alt-1","account":"ACC-ALT","count":1}`, http.StatusOK)
	proc3.stopWithSIGTERM(t)
	if _, err := os.Stat(filepath.Join(altDir, "terms-state.json")); err != nil {
		t.Fatalf("I3_DATA_DIR 应写入 terms-state.json: %v", err)
	}

	procMem := startProcessAndWaitListen(t, t.TempDir(), bin, nil, []string{"ADDR=127.0.0.1:0"})
	memResp := httpJSON(t, http.MethodPost, procMem.base+"/api/invoices/generate",
		`{"key":"mem-1","account":"ACC-MEM","count":1}`, http.StatusOK)
	if !strings.Contains(string(memResp), `"created":true`) {
		t.Fatalf("无目录配置时应优雅兼容内存运行: %s", memResp)
	}
	procMem.stopWithSIGTERM(t)
}
