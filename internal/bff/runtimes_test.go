package bff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeConfigRuntimesAllToolchainsReady(t *testing.T) {
	root := t.TempDir()
	goModDir := filepath.Join(root, "gomod")
	m2Dir := filepath.Join(root, "m2")
	nodeDir := filepath.Join(root, "node24")
	nodeDBDir := filepath.Join(root, "node-db")
	vueDir := filepath.Join(root, "vue3")

	mustMkdirAll(t,
		filepath.Join(goModDir, "cache/download/github.com/go-sql-driver/mysql/@v"),
		filepath.Join(goModDir, "cache/download/github.com/redis/go-redis/v9/@v"),
		filepath.Join(goModDir, "cache/download/github.com/jackc/pgx/v5/@v"),
		filepath.Join(goModDir, "cache/download/modernc.org/sqlite/@v"),
		filepath.Join(m2Dir, "org/springframework/boot/spring-boot-starter-parent/3.3.5"),
		filepath.Join(m2Dir, "com/mysql/mysql-connector-j/8.3.0"),
		filepath.Join(m2Dir, "org/springframework/boot/spring-boot-starter-data-redis/3.3.5"),
		filepath.Join(m2Dir, "org/postgresql/postgresql/42.7.4"),
		filepath.Join(m2Dir, "org/xerial/sqlite-jdbc/3.47.1.0"),
		filepath.Join(m2Dir, "com/h2database/h2/2.2.224"),
		filepath.Join(nodeDir, "node_modules/typescript"),
		filepath.Join(nodeDir, "node_modules/@types/node"),
		filepath.Join(nodeDBDir, "node_modules/mysql2"),
		filepath.Join(nodeDBDir, "node_modules/ioredis"),
		filepath.Join(nodeDBDir, "node_modules/pg"),
		filepath.Join(vueDir, "node_modules/vue"),
		filepath.Join(vueDir, "node_modules/vite"),
	)
	mustWriteFile(t, filepath.Join(goModDir, "cache/download/github.com/go-sql-driver/mysql/@v/v1.11.0.mod"), "module mysql\n")
	mustWriteFile(t, filepath.Join(goModDir, "cache/download/github.com/redis/go-redis/v9/@v/v9.24.1.mod"), "module redis\n")
	mustWriteFile(t, filepath.Join(goModDir, "cache/download/github.com/jackc/pgx/v5/@v/v5.13.0.mod"), "module pgx\n")
	mustWriteFile(t, filepath.Join(goModDir, "cache/download/modernc.org/sqlite/@v/v1.64.0.mod"), "module sqlite\n")
	mustWriteFile(t, filepath.Join(nodeDir, "node_modules/typescript/package.json"), `{"version":"5.9.3"}`)
	mustWriteFile(t, filepath.Join(nodeDir, "node_modules/@types/node/package.json"), `{"version":"24.10.1"}`)
	mustWriteFile(t, filepath.Join(nodeDBDir, "node_modules/mysql2/package.json"), `{"version":"3.11.5"}`)
	mustWriteFile(t, filepath.Join(nodeDBDir, "node_modules/ioredis/package.json"), `{"version":"5.4.2"}`)
	mustWriteFile(t, filepath.Join(nodeDBDir, "node_modules/pg/package.json"), `{"version":"8.13.1"}`)
	mustWriteFile(t, filepath.Join(vueDir, "node_modules/vue/package.json"), `{"version":"3.5.13"}`)
	mustWriteFile(t, filepath.Join(vueDir, "node_modules/vite/package.json"), `{"version":"6.0.7"}`)

	envMap := map[string]string{
		"I3_GO_MODCACHE":        goModDir,
		"I3_JAVA_M2":            m2Dir,
		"I3_NODE_TOOLCHAIN":     nodeDir,
		"I3_NODE_DB_TOOLCHAIN":  nodeDBDir,
		"I3_VUE_TOOLCHAIN":      vueDir,
		"I3_SSH_SIT_HOST":       "10.0.0.1:22",
		"I3_SSH_SIT_DATA_STORE": "MySQL",
	}
	deps := runtimeProbeDeps{
		getenv: func(k string) string { return envMap[k] },
		runCmd: func(_ context.Context, name string, args ...string) (string, error) {
			switch name {
			case "go":
				return "go version go1.26.1 linux/amd64\n", nil
			case "java":
				return "openjdk version \"21.0.6\" 2025-01-21\nOpenJDK Runtime Environment\n", nil
			case "mvn":
				return "Apache Maven 3.9.9 (abc123)\nJava version: 21.0.6\n", nil
			case "node":
				return "v24.22.3\n", nil
			default:
				return "", errors.New("unexpected command: " + name)
			}
		},
		readFile: os.ReadFile,
		readDir:  os.ReadDir,
		stat:     os.Stat,
	}

	s := NewServer(nil, nil, NewSessions(nil), "dapr")
	resp := s.probeConfigRuntimes(context.Background(), deps)

	if resp.ProbedAt == "" {
		t.Fatal("expected non-empty probedAt")
	}
	if len(resp.Languages) != 4 {
		t.Fatalf("expected 4 languages, got %d", len(resp.Languages))
	}

	byID := map[string]runtimeLangStatus{}
	for _, lang := range resp.Languages {
		byID[lang.ID] = lang
	}

	goLang := byID["go"]
	if !goLang.Enabled || goLang.Status != "enabled" || goLang.Version != "go1.26.1" {
		t.Fatalf("unexpected go status: %+v", goLang)
	}
	assertAllDriversReady(t, "go", goLang.Drivers, []string{"mysql", "redis", "postgres", "sqlite"})

	javaLang := byID["java"]
	if !javaLang.Enabled || javaLang.Status != "enabled" || javaLang.Version != "JDK 21.0.6 / Maven 3.9.9" {
		t.Fatalf("unexpected java status: %+v", javaLang)
	}
	assertAllDriversReady(t, "java", javaLang.Drivers, []string{"mysql", "redis", "postgres", "sqlite", "h2"})

	tsLang := byID["typescript"]
	if !tsLang.Enabled || tsLang.Status != "enabled" || tsLang.Version != "Node v24.22.3 / tsc 5.9.3" {
		t.Fatalf("unexpected typescript status: %+v", tsLang)
	}
	if tsLang.Toolchain["vue"] != "3.5.13" || tsLang.Toolchain["vite"] != "6.0.7" {
		t.Fatalf("expected vue/vite versions in toolchain, got %+v", tsLang.Toolchain)
	}
	assertAllDriversReady(t, "typescript", tsLang.Drivers, []string{"mysql", "redis", "postgres", "sqlite"})

	pyLang := byID["python"]
	if pyLang.Enabled || pyLang.Status != "planned" || pyLang.StatusLabel != "待补模板" {
		t.Fatalf("python must honestly report 待补模板, got %+v", pyLang)
	}

	if !resp.DataStore.SSHSITConfigured || resp.DataStore.SSHSITDataStore != "mysql" {
		t.Fatalf("unexpected dataStore status: %+v", resp.DataStore)
	}
	// 不得泄露 I3_SSH_SIT_HOST 原值。
	raw, _ := json.Marshal(resp)
	if strings.Contains(string(raw), "10.0.0.1") {
		t.Fatalf("runtimes response must not leak SSH SIT host: %s", raw)
	}
}

func TestProbeConfigRuntimesMissingToolchains(t *testing.T) {
	deps := runtimeProbeDeps{
		getenv: func(string) string { return "" },
		runCmd: func(_ context.Context, name string, _ ...string) (string, error) {
			if name == "node" {
				return "v24.22.3\n", nil
			}
			return "", errors.New("command not found")
		},
		readFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		readDir:  func(string) ([]os.DirEntry, error) { return nil, os.ErrNotExist },
		stat:     func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	}

	s := NewServer(nil, nil, NewSessions(nil), "dapr")
	resp := s.probeConfigRuntimes(context.Background(), deps)
	byID := map[string]runtimeLangStatus{}
	for _, lang := range resp.Languages {
		byID[lang.ID] = lang
	}

	if byID["go"].Enabled || byID["go"].Status != "unavailable" {
		t.Fatalf("go without binary must be unavailable: %+v", byID["go"])
	}
	if byID["java"].Enabled || byID["java"].Status != "unavailable" {
		t.Fatalf("java without jdk/mvn must be unavailable: %+v", byID["java"])
	}
	if byID["typescript"].Enabled || byID["typescript"].Status != "partial" {
		t.Fatalf("node without tsc must be partial: %+v", byID["typescript"])
	}
	for _, d := range byID["go"].Drivers {
		if d.Ready {
			t.Fatalf("go driver %s must not report ready without cache", d.ID)
		}
	}
}

func TestConfigRuntimesHTTPRoute(t *testing.T) {
	t.Setenv("I3_SSH_SIT_DATA_STORE", "postgres")
	s := NewServer(nil, nil, NewSessions(nil), "dapr")
	req := httptest.NewRequest(http.MethodGet, "/api/config/runtimes", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/config/runtimes status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp configRuntimesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if len(resp.Languages) != 4 {
		t.Fatalf("expected 4 languages, got %d", len(resp.Languages))
	}
	if resp.DataStore.SSHSITDataStore != "postgres" {
		t.Fatalf("expected sshSitDataStore=postgres, got %q", resp.DataStore.SSHSITDataStore)
	}
}

func mustMkdirAll(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertAllDriversReady(t *testing.T, lang string, drivers []runtimeDriverStatus, wantIDs []string) {
	t.Helper()
	got := map[string]runtimeDriverStatus{}
	for _, d := range drivers {
		got[d.ID] = d
	}
	for _, id := range wantIDs {
		d, ok := got[id]
		if !ok || !d.Ready || d.Version == "" {
			t.Fatalf("%s driver %s expected ready with version, got %+v", lang, id, d)
		}
	}
}
