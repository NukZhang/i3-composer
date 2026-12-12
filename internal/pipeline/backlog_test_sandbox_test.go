package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

var backlogTestFixture = map[string]string{
	"go.mod":    "module example.invalid/sandbox\n\ngo 1.22\n",
	"a_test.go": "package sandbox\nimport \"testing\"\nfunc TestOnlyInContainer(t *testing.T) {}\n",
}

func TestDockerTestSandboxSeparatesStdoutAndStderr(t *testing.T) {
	var stream, stdout, stderr bytes.Buffer
	for _, frame := range []struct {
		kind byte
		text string
	}{
		{2, "compiler first\n"},
		{1, "first report\n"},
		{2, "compiler last\n"},
		{1, "last report\n"},
	} {
		header := [8]byte{frame.kind}
		binary.BigEndian.PutUint32(header[4:], uint32(len(frame.text)))
		stream.Write(header[:])
		stream.WriteString(frame.text)
	}
	if err := readBacklogSandboxOutput(&stdout, &stderr, &stream); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "first report\nlast report\n" || stderr.String() != "compiler first\ncompiler last\n" {
		t.Fatalf("Docker outputs crossed or were reordered: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestBacklogTestSandboxCleanupRejectsForeignContainer(t *testing.T) {
	id, image := strings.Repeat("b", 64), "sha256:"+strings.Repeat("a", 64)
	useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != backlogDockerAPI+"/containers/i3-backlog-test-attempt/json" {
			t.Errorf("cleanup touched a container without first proving ownership: %s %s", r.Method, r.URL.Path)
		}
		writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
			"Id": id, "Image": image, "Config": map[string]any{"Labels": map[string]string{backlogTestOwnerLabel: "unrelated"}},
		})
	})
	engine, err := backlogDockerEngineFor()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.client.CloseIdleConnections)
	if err := removeBacklogTestSandbox(t.Context(), engine, "i3-backlog-test-attempt", "", image,
		map[string]string{backlogTestOwnerLabel: "attempt", backlogTestRunLabel: "our-run"}); err == nil {
		t.Fatal("cleanup must reject an unowned name after an ambiguous create")
	}
}

func TestBacklogTestSandboxOnlyPollsUncertainCreate(t *testing.T) {
	const daemonText = "daemon denied /private/runtime.sock at 192.0.2.7:2375"
	imageID := "sha256:" + strings.Repeat("a", 64)
	id := strings.Repeat("b", 64)
	for _, tc := range []struct {
		name                     string
		create                   func(http.ResponseWriter)
		wantLookups, wantDeletes int32
		wantMessage              string
	}{
		{"disconnect", func(w http.ResponseWriter) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, 2, 1, "无法确认自动测试沙箱创建结果"},
		{"unusable receipt", func(w http.ResponseWriter) {
			writeBacklogDockerJSON(w, http.StatusCreated, map[string]string{"Id": "unusable receipt"})
		}, 2, 1, "无法确认自动测试沙箱创建结果"},
		{"gateway timeout stays unconfirmed", func(w http.ResponseWriter) {
			writeBacklogDockerJSON(w, http.StatusGatewayTimeout, map[string]string{"Message": daemonText})
		}, backlogTestCreateLookups, 0, "无法确认自动测试沙箱已回收"},
		{"explicit rejection", func(w http.ResponseWriter) {
			writeBacklogDockerJSON(w, http.StatusConflict, map[string]string{"Message": daemonText})
		}, 0, 0, "Docker 拒绝创建自动测试沙箱"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups, deletes atomic.Int32
			var mu sync.Mutex
			var name string
			var labels map[string]string
			useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, backlogDockerAPI)
				mu.Lock()
				defer mu.Unlock()
				switch r.Method + " " + path {
				case "GET /images/local-only-go:fixture/json":
					writeBacklogDockerJSON(w, http.StatusOK, map[string]string{"Id": imageID, "Os": "linux"})
				case "POST /containers/create":
					var request struct{ Labels map[string]string }
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					name, labels = r.URL.Query().Get("name"), request.Labels
					tc.create(w)
				case "GET /containers/" + name + "/json":
					if lookups.Add(1) == 1 || tc.wantDeletes == 0 {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
						"Id": id, "Image": imageID, "Config": map[string]any{"Labels": labels},
					})
				case "DELETE /containers/" + id:
					deletes.Add(1)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("uncertain or rejected create must not start a container: %s %s", r.Method, path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			p := &Pipeline{Store: artifacts.New(t.TempDir())}
			report, err := p.TestBacklogSource(t.Context(), "late-create", backlogTestFixture)
			if err != nil || !strings.Contains(report.Error, tc.wantMessage) || strings.Contains(report.Error, "/private/") ||
				strings.Contains(report.Error, "192.0.2.7") || strings.Contains(report.Error, "http://docker") ||
				report.ExecutedAt != "" || report.LogDigest != "" {
				t.Fatalf("unexpected create failure report: %+v, %v", report, err)
			}
			if lookups.Load() != tc.wantLookups || deletes.Load() != tc.wantDeletes {
				t.Fatalf("lookups %d and deletes %d, want %d and %d", lookups.Load(), deletes.Load(), tc.wantLookups, tc.wantDeletes)
			}
		})
	}
}

func TestBacklogTestSandboxReportsFixedSetupErrors(t *testing.T) {
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "private.registry.invalid/local-go:fixture")
	t.Setenv(backlogTestDockerSocket, "")
	t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", "/private/runner/internal-docker.sock")
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	report, err := p.TestBacklogSource(t.Context(), "bad-socket", backlogTestFixture)
	if err != nil || !strings.Contains(report.Error, "BACKLOG_RUN_DOCKER_SOCKET") || strings.Contains(report.Error, "/private/") {
		t.Fatalf("expected actionable socket error without filesystem detail: %q, %v", report.Error, err)
	}
	const daemonText = "daemon denied /private/runtime.sock at 192.0.2.7:2375"
	useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		writeBacklogDockerJSON(w, http.StatusNotFound, map[string]string{"Message": daemonText})
	})
	report, err = p.TestBacklogSource(t.Context(), "bad-image", backlogTestFixture)
	if err != nil || !strings.Contains(report.Error, "BACKLOG_TEST_GO_IMAGE") ||
		strings.Contains(report.Error, "/private/") || strings.Contains(report.Error, "192.0.2.7") {
		t.Fatalf("expected actionable image error without daemon detail: %q, %v", report.Error, err)
	}
}

func TestBacklogTestSandboxUsesDedicatedSocket(t *testing.T) {
	useBacklogTestDockerSocket(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	preview := os.Getenv(backlogDockerSocket)
	useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != backlogDockerAPI+"/images/local-only-go:fixture/json" {
			t.Errorf("unexpected dedicated socket request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	})
	t.Setenv(backlogTestDockerSocket, os.Getenv(backlogDockerSocket))
	t.Setenv(backlogDockerSocket, preview)

	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	report, err := p.TestBacklogSource(t.Context(), "dedicated-socket", backlogTestFixture)
	if err != nil || !strings.Contains(report.Error, "未找到 "+backlogTestImage) {
		t.Fatalf("expected image lookup on dedicated socket: %q, %v", report.Error, err)
	}
	engine, err := backlogDockerEngineFor()
	if err != nil {
		t.Fatal(err)
	}
	defer engine.client.CloseIdleConnections()
	if err := engine.json(t.Context(), http.MethodGet, "/_ping", nil, nil); !backlogDockerStatus(err, http.StatusTeapot) {
		t.Fatalf("preview must still use the original socket: %v", err)
	}

	t.Setenv(backlogTestDockerSocket, filepath.Join(t.TempDir(), "missing.sock"))
	report, err = p.TestBacklogSource(t.Context(), "missing-dedicated-socket", backlogTestFixture)
	if err != nil || !strings.Contains(report.Error, backlogTestDockerSocket) {
		t.Fatalf("invalid dedicated socket must not fall back to preview: %q, %v", report.Error, err)
	}
}

func goSandboxIsolationFiles() map[string]string {
	return map[string]string{
		"go.mod": backlogTestFixture["go.mod"],
		"a_test.go": `package sandbox
import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestOnlyInContainer(t *testing.T) {
	if os.Geteuid() != 65532 || os.Getegid() != 65532 || os.Getenv("HOME") != "/work/home" || os.Getenv("TMPDIR") != "/work/tmp" {
		t.Fatal("sandbox identity and work directories must be fixed")
	}
	for _, key := range []string{"I3_SANDBOX_TEST_SECRET", "DOCKER_HOST", "OPENAI_API_KEY", "GITLAB_TOKEN"} {
		if _, found := os.LookupEnv(key); found {
			t.Fatalf("unexpected environment key: %s", key)
		}
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var loopback string
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			if iface.Flags&net.FlagUp != 0 {
				loopback = iface.Name
			}
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			t.Fatal(err)
		}
		// 内核可能为新网络命名空间创建备用隧道设备。
		if iface.Flags&net.FlagUp != 0 || len(addresses) != 0 {
			t.Fatalf("non-loopback interface %s has flags %s and %d addresses", iface.Name, iface.Flags, len(addresses))
		}
	}
	if loopback == "" {
		t.Fatal("sandbox must have an up loopback interface")
	}
	assertNoSandboxRoutes(t, loopback)
	status, err := os.ReadFile("/proc/self/status")
	if err != nil || !strings.Contains(string(status), "NoNewPrivs:\t1") ||
		!strings.Contains(string(status), "CapEff:\t0000000000000000") {
		t.Fatal("sandbox capabilities and no-new-privileges must be enforced")
	}
	mounts, err := os.ReadFile("/proc/mounts")
	if err != nil {
		t.Fatal(err)
	}
	rootReadOnly, scratchTmpfs := false, false
	for _, line := range strings.Split(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 { continue }
		if fields[1] == "/" { rootReadOnly = strings.HasPrefix(fields[3], "ro,") || fields[3] == "ro" }
		if fields[1] == "/work" {
			scratchTmpfs = fields[2] == "tmpfs" && !strings.Contains(","+fields[3]+",", ",noexec,")
		}
	}
	if !rootReadOnly || !scratchTmpfs {
		t.Fatal("root must be read-only and work must be executable tmpfs")
	}
	file, err := os.CreateTemp("", "sandbox-work-")
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
}

func assertNoSandboxRoutes(t *testing.T, loopback string) {
	t.Helper()
	ipv4, err := os.ReadFile("/proc/net/route")
	if err != nil {
		t.Fatal(err)
	}
	header, entries, _ := strings.Cut(string(ipv4), "\n")
	if !strings.HasPrefix(header, "Iface\t") || strings.TrimSpace(entries) != "" {
		t.Fatal("sandbox must have an empty IPv4 main routing table")
	}
	ipv6, err := os.ReadFile("/proc/net/ipv6_route")
	if err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 32)
	const rejectRoute = 0x200 // Linux RTF_REJECT.
	for _, line := range strings.Split(string(ipv6), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 10 {
			t.Fatal("unexpected IPv6 route table format")
		}
		flags, err := strconv.ParseUint(fields[8], 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		// 仅接受内核的默认拒绝记录或 ::1 本地路由。
		rejectedDefault := fields[0] == zero && fields[1] == "00" && flags&rejectRoute != 0
		loopbackLocal := fields[0] == zero[:31]+"1" && fields[1] == "80"
		if fields[9] != loopback || fields[4] != zero || (!rejectedDefault && !loopbackLocal) {
			t.Fatalf("unexpected IPv6 route on %s", fields[9])
		}
	}
}
`,
	}
}

func TestBacklogTestSandboxRealDocker(t *testing.T) {
	if os.Getenv("I3_BACKLOG_TEST_DOCKER") != "1" {
		t.Skip("enable only with a dedicated Docker engine and a locally preinstalled Go image")
	}
	t.Setenv("I3_SANDBOX_TEST_SECRET", "sandbox-host-canary")
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	runID := "sandbox-fixture-" + filepath.Base(t.TempDir()) + "-" + time.Now().Format("150405.000000000")
	report, err := p.TestBacklogSource(t.Context(), runID, goSandboxIsolationFiles())
	if err != nil || report.Error != "" || report.LogDigest == "" || report.ExecutedAt == "" ||
		len(report.Cases) != 1 || report.Cases[0].Status != "passed" {
		t.Fatalf("real Docker sandbox report = %+v, %v", report, err)
	}
	assertDockerTestSandboxRemoved(t, runID)
}

func assertDockerTestSandboxRemoved(t *testing.T, runID string) {
	t.Helper()
	engine, err := backlogDockerEngineForEnv(backlogTestSocketEnv())
	if err != nil {
		t.Fatal(err)
	}
	defer engine.client.CloseIdleConnections()
	runHash := strings.TrimPrefix(artifacts.DigestOf([]byte(runID)), "sha256:")
	filters, err := json.Marshal(map[string][]string{"label": {backlogTestRunLabel + "=" + runHash}})
	if err != nil {
		t.Fatal(err)
	}
	var remaining []struct{ ID string }
	query := url.Values{"all": {"1"}, "filters": {string(filters)}}
	if err := engine.json(t.Context(), http.MethodGet, "/containers/json?"+query.Encode(), nil, &remaining); err != nil || len(remaining) != 0 {
		t.Fatalf("expected exact temporary container to be removed: %v, %v", remaining, err)
	}
}

func TestBacklogTestSandboxFailsClosedWithoutImageOrSocket(t *testing.T) {
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "")
	t.Setenv(backlogTestDockerSocket, "")
	t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", "")
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	for _, missing := range []string{"BACKLOG_TEST_GO_IMAGE", "BACKLOG_RUN_DOCKER_SOCKET"} {
		report, err := p.TestBacklogSource(t.Context(), "closed", backlogTestFixture)
		if err != nil || !strings.Contains(report.Error, missing) || report.ExecutedAt != "" ||
			report.LogDigest != "" || len(report.Cases) != 0 {
			t.Fatalf("missing %s must block before Go execution: %+v, %v", missing, report, err)
		}
		t.Setenv("BACKLOG_TEST_GO_IMAGE", "local-only-go:fixture")
	}
}

func useBacklogTestDockerSocket(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "i3-go-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	t.Setenv(backlogTestDockerSocket, "")
	t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", socket)
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "local-only-go:fixture")
}

func TestBacklogTestSandboxDoesNotPullOrAcceptDeclaredVolumes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		vol    map[string]any
	}{
		{"missing image", http.StatusNotFound, nil},
		{"declared volume", http.StatusOK, map[string]any{"/volume": struct{}{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != backlogDockerAPI+"/images/local-only-go:fixture/json" {
					t.Errorf("unexpected request for unavailable or unsuitable image: %s %s", r.Method, r.URL.Path)
				}
				writeBacklogDockerJSON(w, tc.status, map[string]any{
					"Id": "sha256:" + strings.Repeat("a", 64), "Os": "linux",
					"Config": map[string]any{"Volumes": tc.vol},
				})
			})
			p := &Pipeline{Store: artifacts.New(t.TempDir())}
			report, err := p.TestBacklogSource(t.Context(), "no-pull", backlogTestFixture)
			if err != nil || report.Error == "" || report.ExecutedAt != "" || report.LogDigest != "" {
				t.Fatalf("unavailable or unsuitable image must fail closed: %+v, %v", report, err)
			}
		})
	}
}

func TestBacklogTestSandboxRunsFixedCommandAndCleansExactContainer(t *testing.T) {
	imageID := "sha256:" + strings.Repeat("a", 64)
	id := strings.Repeat("b", 64)
	var mu sync.Mutex
	var labels map[string]string
	var calls []string
	var started atomic.Bool
	t.Setenv("I3_SANDBOX_TEST_SECRET", "never-forward-host")
	useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, backlogDockerAPI)
		mu.Lock()
		calls = append(calls, r.Method+" "+path)
		mu.Unlock()
		switch r.Method + " " + path {
		case "GET /images/local-only-go:fixture/json":
			writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
				"Id": imageID, "Os": "linux",
				"Config": map[string]any{"Env": []string{"IMAGE_ONLY=never-forward-image", "PATH=/image"}},
			})
		case "POST /containers/create":
			var config struct {
				Image, User               string
				Env, Entrypoint, Cmd      []string
				Labels                    map[string]string
				HostConfig                map[string]json.RawMessage
				OpenStdin, StdinOnce, Tty bool
			}
			if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
				t.Error(err)
			}
			wantSettings := map[string]string{
				"NetworkMode": `"none"`, "IpcMode": `"private"`, "ReadonlyRootfs": "true",
				"CapDrop": `["ALL"]`, "SecurityOpt": `["no-new-privileges"]`,
				"PidsLimit": "128", "Memory": "805306368", "MemorySwap": "805306368",
				"NanoCpus": "2000000000", "ShmSize": "16777216",
				"Tmpfs":     `{"/work":"rw,nosuid,nodev,exec,size=536870912,mode=0700,uid=65532,gid=65532"}`,
				"LogConfig": `{"Type":"none"}`,
			}
			for field, want := range wantSettings {
				if got := string(config.HostConfig[field]); got != want {
					t.Errorf("%s = %s, want %s", field, got, want)
				}
			}
			for _, field := range []string{"Binds", "Devices", "Mounts", "PortBindings", "VolumesFrom", "Privileged", "CapAdd"} {
				if _, exists := config.HostConfig[field]; exists {
					t.Errorf("unexpected host resource setting %s", field)
				}
			}
			if config.Image != imageID || config.User != "65532:65532" || config.Tty || !config.OpenStdin || !config.StdinOnce ||
				!slices.Equal(config.Entrypoint, []string{"/bin/sh", "-euc"}) || len(config.Cmd) != 1 ||
				!strings.Contains(config.Cmd[0], "/usr/local/go/bin/go test -json -count=1 -mod=readonly") ||
				!slices.Contains(config.Env, "IMAGE_ONLY") || !slices.Contains(config.Env, "GOPROXY=off") ||
				strings.Contains(strings.Join(config.Env, "\n"), "never-forward") {
				t.Errorf("unexpected isolated command or environment: %+v", config)
			}
			mu.Lock()
			labels = config.Labels
			mu.Unlock()
			if want := "i3-backlog-test-" + config.Labels[backlogTestOwnerLabel]; r.URL.Query().Get("name") != want ||
				config.Labels[backlogTestOwnerLabel] == "" || !backlogDockerID.MatchString(config.Labels[backlogTestRunLabel]) {
				t.Errorf("unexpected ownership: name=%s labels=%v", r.URL.Query().Get("name"), config.Labels)
			}
			writeBacklogDockerJSON(w, http.StatusCreated, map[string]string{"Id": id})
		case "POST /containers/" + id + "/attach":
			if r.Header.Get("Upgrade") != "tcp" || r.URL.Query().Get("stdin") != "1" || r.URL.Query().Get("stream") != "1" {
				t.Errorf("attach missing input or streaming: %s", r.URL)
			}
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_, _ = fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = rw.Flush()
			workspace := map[string]string{}
			archive := tar.NewReader(rw)
			for {
				header, err := archive.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				content, err := io.ReadAll(archive)
				if err != nil || header.Typeflag != tar.TypeReg || header.Mode != 0o600 {
					t.Errorf("unexpected tar entry %q: %v", header.Name, err)
					return
				}
				workspace[header.Name] = string(content)
			}
			if _, err := io.Copy(io.Discard, rw); err != nil || !started.Load() || !reflect.DeepEqual(workspace, backlogTestFixture) {
				t.Errorf("test source was not passed verbatim through the started container: %v, %v", workspace, err)
			}
			log := "{\"Action\":\"pass\",\"Package\":\"example.invalid/sandbox\",\"Test\":\"TestOnlyInContainer\"}\n"
			header := [8]byte{1}
			binary.BigEndian.PutUint32(header[4:], uint32(len(log)))
			_, _ = rw.Write(header[:])
			_, _ = rw.WriteString(log)
			_ = rw.Flush()
		case "POST /containers/" + id + "/start":
			started.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "POST /containers/" + id + "/wait":
			writeBacklogDockerJSON(w, http.StatusOK, map[string]int{"StatusCode": 0})
		case "GET /containers/" + id + "/json":
			mu.Lock()
			owned := labels
			mu.Unlock()
			writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
				"Id": id, "Image": imageID, "Config": map[string]any{"Labels": owned},
			})
		case "DELETE /containers/" + id:
			if r.URL.Query().Get("force") != "1" {
				t.Error("cleanup does not cover a still-running sandbox")
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	report, err := p.TestBacklogSource(t.Context(), "run-01", backlogTestFixture)
	if err != nil || report.Error != "" || report.LogDigest == "" || report.ExecutedAt == "" ||
		len(report.Cases) != 1 || report.Cases[0].Status != "passed" {
		t.Fatalf("sandbox report = %+v, %v", report, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"GET /images/local-only-go:fixture/json", "POST /containers/create",
		"POST /containers/" + id + "/attach", "POST /containers/" + id + "/start", "POST /containers/" + id + "/wait",
		"GET /containers/" + id + "/json", "DELETE /containers/" + id}; !slices.Equal(calls, want) {
		t.Errorf("requests = %v, want %v", calls, want)
	}
}

func TestBacklogTestSandboxReusesImageOfflineGoModCache(t *testing.T) {
	cases := []struct {
		name           string
		imageEnv       []string
		wantGoModCache string
	}{
		{
			name:           "valid image I3_GO_MODCACHE overrides GOMODCACHE",
			imageEnv:       []string{"I3_GO_MODCACHE=/app/toolchains/gomod", "IMAGE_ONLY=strip-me"},
			wantGoModCache: "GOMODCACHE=/app/toolchains/gomod",
		},
		{
			name:           "invalid relative I3_GO_MODCACHE falls back to /work/modcache",
			imageEnv:       []string{"I3_GO_MODCACHE=../escape"},
			wantGoModCache: "GOMODCACHE=/work/modcache",
		},
		{
			name:           "absent I3_GO_MODCACHE preserves /work/modcache",
			imageEnv:       []string{"PATH=/usr/local/go/bin"},
			wantGoModCache: "GOMODCACHE=/work/modcache",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := backlogTestSandboxImage{ID: "sha256:" + strings.Repeat("a", 64), OS: "linux"}
			img.Config.Env = tc.imageEnv
			cfg := dockerTestSandboxConfig{
				imageEnv: backlogTestImage,
				setup:    backlogGoSandboxModCacheSetup,
				command:  backlogTestSandboxCommand,
				env:      backlogGoSandboxEnv,
			}
			containerCfg := backlogTestContainerConfig(img, map[string]string{backlogTestOwnerLabel: "test"}, cfg)
			env, _ := containerCfg["Env"].([]string)
			if !slices.Contains(env, tc.wantGoModCache) {
				t.Fatalf("expected %q in sandbox env, got %v", tc.wantGoModCache, env)
			}
			if !slices.Contains(env, "GOPROXY=off") || !slices.Contains(env, "GOSUMDB=off") {
				t.Fatalf("offline Go flags must remain intact: %v", env)
			}
		})
	}
}

func withShortBacklogDeleteBackoffs(t *testing.T) {
	t.Helper()
	orig := backlogTestDeleteRetryBackoffs
	backlogTestDeleteRetryBackoffs = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
	t.Cleanup(func() { backlogTestDeleteRetryBackoffs = orig })
}

func TestBacklogTestSandboxCleanupDefaults(t *testing.T) {
	if backlogTestCleanupTimeout != 30*time.Second {
		t.Fatalf("backlogTestCleanupTimeout = %v, want 30s", backlogTestCleanupTimeout)
	}
	if backlogTestDeleteAttempts != 3 {
		t.Fatalf("backlogTestDeleteAttempts = %d, want 3", backlogTestDeleteAttempts)
	}
	wantBackoffs := []time.Duration{200 * time.Millisecond, 600 * time.Millisecond}
	if !slices.Equal(backlogTestDeleteRetryBackoffs, wantBackoffs) {
		t.Fatalf("backlogTestDeleteRetryBackoffs = %v, want %v", backlogTestDeleteRetryBackoffs, wantBackoffs)
	}
}

func TestBacklogTestSandboxCleanupRetriesTransientDelete(t *testing.T) {
	withShortBacklogDeleteBackoffs(t)
	imageID := "sha256:" + strings.Repeat("a", 64)
	id := strings.Repeat("b", 64)
	labels := map[string]string{backlogTestOwnerLabel: "attempt-retry", backlogTestRunLabel: "run-hash-retry"}

	for _, tc := range []struct {
		name          string
		clientTimeout time.Duration
		onDelete      func(attempt int32, w http.ResponseWriter, r *http.Request)
		wantDeletes   int32
	}{
		{
			name: "503_then_204",
			onDelete: func(attempt int32, w http.ResponseWriter, _ *http.Request) {
				if attempt == 1 {
					writeBacklogDockerJSON(w, http.StatusServiceUnavailable, map[string]string{"Message": "daemon busy"})
					return
				}
				w.WriteHeader(http.StatusNoContent)
			},
			wantDeletes: 2,
		},
		{
			name: "409_removal_in_progress_then_204",
			onDelete: func(attempt int32, w http.ResponseWriter, _ *http.Request) {
				if attempt == 1 {
					writeBacklogDockerJSON(w, http.StatusConflict, map[string]string{"Message": "removal of container " + id + " is already in progress"})
					return
				}
				w.WriteHeader(http.StatusNoContent)
			},
			wantDeletes: 2,
		},
		{
			name:          "transient_timeout_then_204",
			clientTimeout: 50 * time.Millisecond,
			onDelete: func(attempt int32, w http.ResponseWriter, r *http.Request) {
				if attempt == 1 {
					select {
					case <-r.Context().Done():
					case <-time.After(250 * time.Millisecond):
					}
					return
				}
				w.WriteHeader(http.StatusNoContent)
			},
			wantDeletes: 2,
		},
		{
			name: "transient_disconnect_then_204",
			onDelete: func(attempt int32, w http.ResponseWriter, _ *http.Request) {
				if attempt == 1 {
					if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
						_ = conn.Close()
					}
					return
				}
				w.WriteHeader(http.StatusNoContent)
			},
			wantDeletes: 2,
		},
		{
			name: "retry_hits_404_idempotent_success",
			onDelete: func(attempt int32, w http.ResponseWriter, _ *http.Request) {
				if attempt == 1 {
					writeBacklogDockerJSON(w, http.StatusConflict, map[string]string{"Message": "removal of container " + id + " is already in progress"})
					return
				}
				writeBacklogDockerJSON(w, http.StatusNotFound, map[string]string{"Message": "No such container: " + id})
			},
			wantDeletes: 2,
		},
		{
			name: "two_transient_errors_then_third_attempt_204",
			onDelete: func(attempt int32, w http.ResponseWriter, _ *http.Request) {
				switch attempt {
				case 1:
					writeBacklogDockerJSON(w, http.StatusConflict, map[string]string{"Message": "removal already in progress"})
				case 2:
					writeBacklogDockerJSON(w, http.StatusInternalServerError, map[string]string{"Message": "overlayfs device or resource busy"})
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			},
			wantDeletes: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var inspects, deletes atomic.Int32
			useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, backlogDockerAPI)
				switch r.Method + " " + path {
				case "GET /containers/" + id + "/json":
					inspects.Add(1)
					writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
						"Id": id, "Image": imageID, "Config": map[string]any{"Labels": labels},
					})
				case "DELETE /containers/" + id:
					if r.URL.Query().Get("force") != "1" {
						t.Errorf("expected force=1 on cleanup delete, got %s", r.URL.RawQuery)
					}
					tc.onDelete(deletes.Add(1), w, r)
				default:
					t.Errorf("unexpected cleanup request: %s %s", r.Method, path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			engine, err := backlogDockerEngineFor()
			if err != nil {
				t.Fatal(err)
			}
			if tc.clientTimeout > 0 {
				engine.client.Timeout = tc.clientTimeout
			}
			t.Cleanup(engine.client.CloseIdleConnections)

			if err := removeBacklogTestSandbox(t.Context(), engine, "i3-backlog-test-attempt-retry", id, imageID, labels); err != nil {
				t.Fatalf("removeBacklogTestSandbox() error = %v, want nil", err)
			}
			if inspects.Load() != 1 || deletes.Load() != tc.wantDeletes {
				t.Fatalf("inspects=%d deletes=%d, want 1 and %d", inspects.Load(), deletes.Load(), tc.wantDeletes)
			}
		})
	}
}

func TestBacklogTestSandboxCleanupFailsClosedOnDeleteError(t *testing.T) {
	withShortBacklogDeleteBackoffs(t)
	imageID := "sha256:" + strings.Repeat("a", 64)
	id := strings.Repeat("b", 64)
	labels := map[string]string{backlogTestOwnerLabel: "attempt-fail", backlogTestRunLabel: "run-hash-fail"}

	for _, tc := range []struct {
		name          string
		clientTimeout time.Duration
		onDelete      func(w http.ResponseWriter, r *http.Request)
		wantDeletes   int32
	}{
		{
			name: "exhausts_retries_on_503",
			onDelete: func(w http.ResponseWriter, _ *http.Request) {
				writeBacklogDockerJSON(w, http.StatusServiceUnavailable, map[string]string{"Message": "daemon overloaded"})
			},
			wantDeletes: backlogTestDeleteAttempts,
		},
		{
			name: "exhausts_retries_on_409",
			onDelete: func(w http.ResponseWriter, _ *http.Request) {
				writeBacklogDockerJSON(w, http.StatusConflict, map[string]string{"Message": "removal already in progress"})
			},
			wantDeletes: backlogTestDeleteAttempts,
		},
		{
			name:          "exhausts_retries_on_timeout",
			clientTimeout: 40 * time.Millisecond,
			onDelete: func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(200 * time.Millisecond):
				}
			},
			wantDeletes: backlogTestDeleteAttempts,
		},
		{
			name: "no_retry_on_400",
			onDelete: func(w http.ResponseWriter, _ *http.Request) {
				writeBacklogDockerJSON(w, http.StatusBadRequest, map[string]string{"Message": "bad parameter"})
			},
			wantDeletes: 1,
		},
		{
			name: "no_retry_on_401",
			onDelete: func(w http.ResponseWriter, _ *http.Request) {
				writeBacklogDockerJSON(w, http.StatusUnauthorized, map[string]string{"Message": "unauthorized"})
			},
			wantDeletes: 1,
		},
		{
			name: "no_retry_on_403",
			onDelete: func(w http.ResponseWriter, _ *http.Request) {
				writeBacklogDockerJSON(w, http.StatusForbidden, map[string]string{"Message": "forbidden"})
			},
			wantDeletes: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deletes atomic.Int32
			useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, backlogDockerAPI)
				switch r.Method + " " + path {
				case "GET /containers/" + id + "/json":
					writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
						"Id": id, "Image": imageID, "Config": map[string]any{"Labels": labels},
					})
				case "DELETE /containers/" + id:
					deletes.Add(1)
					tc.onDelete(w, r)
				default:
					t.Errorf("unexpected cleanup request: %s %s", r.Method, path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			engine, err := backlogDockerEngineFor()
			if err != nil {
				t.Fatal(err)
			}
			if tc.clientTimeout > 0 {
				engine.client.Timeout = tc.clientTimeout
			}
			t.Cleanup(engine.client.CloseIdleConnections)

			err = removeBacklogTestSandbox(t.Context(), engine, "i3-backlog-test-attempt-fail", id, imageID, labels)
			if !errors.Is(err, errBacklogSandboxCleanup) {
				t.Fatalf("removeBacklogTestSandbox() error = %v, want %v", err, errBacklogSandboxCleanup)
			}
			if deletes.Load() != tc.wantDeletes {
				t.Fatalf("deletes = %d, want %d", deletes.Load(), tc.wantDeletes)
			}
		})
	}
}

func TestBacklogTestSandboxCleanupRespectsContextCancelDuringBackoff(t *testing.T) {
	imageID := "sha256:" + strings.Repeat("a", 64)
	id := strings.Repeat("b", 64)
	labels := map[string]string{backlogTestOwnerLabel: "attempt-cancel", backlogTestRunLabel: "run-hash-cancel"}

	var deletes atomic.Int32
	useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, backlogDockerAPI)
		switch r.Method + " " + path {
		case "GET /containers/" + id + "/json":
			writeBacklogDockerJSON(w, http.StatusOK, map[string]any{
				"Id": id, "Image": imageID, "Config": map[string]any{"Labels": labels},
			})
		case "DELETE /containers/" + id:
			deletes.Add(1)
			writeBacklogDockerJSON(w, http.StatusServiceUnavailable, map[string]string{"Message": "daemon busy"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	engine, err := backlogDockerEngineFor()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.client.CloseIdleConnections)

	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = removeBacklogTestSandbox(ctx, engine, "i3-backlog-test-attempt-cancel", id, imageID, labels)
	if !errors.Is(err, errBacklogSandboxCleanup) {
		t.Fatalf("removeBacklogTestSandbox() error = %v, want %v", err, errBacklogSandboxCleanup)
	}
	if deletes.Load() != 1 {
		t.Fatalf("deletes = %d, want 1 when context expires during backoff", deletes.Load())
	}
	if elapsed := time.Since(start); elapsed >= 180*time.Millisecond {
		t.Fatalf("cleanup waited %v instead of stopping promptly on ctx cancellation", elapsed)
	}
}
