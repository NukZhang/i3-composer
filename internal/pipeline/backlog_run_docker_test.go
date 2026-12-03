package pipeline

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

func TestStartBacklogImage(t *testing.T) {
	binary := compileBacklogDockerFixture(t)
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	digest, _, err := p.Store.Put(binary)
	if err != nil {
		t.Fatal(err)
	}
	otherDigest, _, err := p.Store.Put(append(bytes.Clone(binary), 0))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("disabled and invalid inputs", func(t *testing.T) {
		t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", "")
		t.Setenv("DOCKER_HOST", "tcp://192.0.2.1:2375")
		for _, tc := range []struct{ key, env, digest, want string }{
			{"run-01", "dev", digest, "BACKLOG_RUN_DOCKER_SOCKET"},
			{"run-01", "prod", digest, "dev"},
			{"../run", "dev", digest, "runKey"},
			{"run-01", "dev", "sha256:../bad", "digest"},
		} {
			got, err := p.StartBacklogImage(t.Context(), tc.key, tc.env, tc.digest)
			if got != (BacklogImageRun{}) || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("StartBacklogImage(%q, %q, %q) = %+v, %v, want %q", tc.key, tc.env, tc.digest, got, err, tc.want)
			}
		}
	})

	t.Run("pinned image and read-only preview reconcile on retry", func(t *testing.T) {
		fake := newBacklogDockerFake(t, binary, http.StatusNotFound)
		got, err := p.StartBacklogImage(t.Context(), "run-01", "dev", digest)
		if err != nil {
			t.Fatal(err)
		}
		if want := (BacklogImageRun{ImageDigest: fake.imageID, ContainerID: fake.containerID, PreviewURL: fake.preview.URL}); got != want {
			t.Fatalf("run = %+v, want %+v", got, want)
		}

		again, err := p.StartBacklogImage(t.Context(), "run-01", "dev", digest)
		if err != nil || again != got {
			t.Fatalf("retry = %+v, %v, want %+v", again, err, got)
		}
		if _, err := p.StartBacklogImage(t.Context(), "run-01", "dev", otherDigest); err == nil {
			t.Fatal("changed content reused the container")
		}

		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.builds != 1 || fake.creates != 1 || fake.starts != 1 || len(fake.deletes) != 0 {
			t.Fatalf("Docker mutations = build %d, create %d, start %d, delete %v", fake.builds, fake.creates, fake.starts, fake.deletes)
		}
		if got := strings.Join(fake.probes, " "); got != "/healthz / /records/00000000000000000000000000000000 /healthz?preview /healthz / /records/00000000000000000000000000000000 /healthz?preview" {
			t.Fatalf("probes = %s", got)
		}
	})

	t.Run("root preview uses the verified URL", func(t *testing.T) {
		fake := newBacklogDockerFake(t, binary, http.StatusOK)
		got, err := p.StartBacklogImage(t.Context(), "run-02", "test", digest)
		if err != nil || got.PreviewURL != fake.preview.URL {
			t.Fatalf("run = %+v, %v", got, err)
		}
		fake.mu.Lock()
		fake.starts = 0 // 模拟服务退出，同一次活动重试应重启原容器。
		fake.mu.Unlock()
		restarted, err := p.StartBacklogImage(t.Context(), "run-02", "test", digest)
		if err != nil || restarted != got {
			t.Fatalf("restart = %+v, %v, want %+v", restarted, err, got)
		}
	})

	for _, tc := range []struct {
		name        string
		configure   func(*backlogDockerFake)
		wantDeletes string
	}{
		{"preview failure", func(f *backlogDockerFake) { f.rootStatus = http.StatusBadGateway }, "container image"},
		{"redirect is not a preview", func(f *backlogDockerFake) { f.rootStatus = http.StatusFound }, "container image"},
		{"mismatched running image", func(f *backlogDockerFake) { f.wrongImage = true }, "container image"},
		{"unowned name collision", func(f *backlogDockerFake) { f.createConflict = true }, "image"},
		{"build stream returns error after aux ID", func(f *backlogDockerFake) { f.buildError = true }, "image"},
		{"published on all interfaces", func(f *backlogDockerFake) { f.hostIP = "0.0.0.0" }, "container image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newBacklogDockerFake(t, binary, http.StatusOK)
			fake.mu.Lock()
			tc.configure(fake)
			fake.mu.Unlock()
			got, err := p.StartBacklogImage(t.Context(), "run-03", "test", digest)
			if err == nil || got != (BacklogImageRun{}) {
				t.Fatalf("failed deployment reported evidence: %+v, %v", got, err)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if got := strings.Join(fake.deletes, " "); got != tc.wantDeletes {
				t.Errorf("deletes = %q, want %q", got, tc.wantDeletes)
			}
		})
	}

	t.Run("configured network identity must match and never publishes a port", func(t *testing.T) {
		fake := newBacklogDockerFake(t, binary, http.StatusOK)
		t.Setenv("BACKLOG_RUN_DOCKER_NETWORK", "preview")
		fake.mu.Lock()
		fake.network = "preview"
		fake.mu.Unlock()
		got, err := p.StartBacklogImage(t.Context(), "run-04", "dev", digest)
		if err == nil || got != (BacklogImageRun{}) || !strings.Contains(err.Error(), "preview") {
			t.Fatalf("wrong network ID produced evidence: %+v, %v", got, err)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.starts != 1 || len(fake.probes) != 0 || strings.Join(fake.deletes, " ") != "container image" {
			t.Errorf("starts = %d, probes = %v, deletes = %v", fake.starts, fake.probes, fake.deletes)
		}
	})
}

func TestResumeBacklogImageAcrossUpgrade(t *testing.T) {
	binary := compileBacklogDockerFixture(t)
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	oldDigest, _, err := p.Store.Put(binary)
	if err != nil {
		t.Fatal(err)
	}
	newDigest, _, err := p.Store.Put(append(bytes.Clone(binary), 0))
	if err != nil {
		t.Fatal(err)
	}
	fake := newBacklogDockerFake(t, binary, http.StatusNotFound)
	ctx := t.Context()
	const runID, env = "upgrade-run", "dev"
	if digest, image, err := p.ResumeBacklogImage(ctx, runID, env); err != nil || digest != "" || image != (BacklogImageRun{}) {
		t.Fatalf("no previous container = %q, %+v, %v", digest, image, err)
	}
	before, err := p.StartBacklogImage(ctx, runID, env, oldDigest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.StartBacklogImage(ctx, runID, env, newDigest); err == nil {
		t.Fatal("the strict start accepted a digest change")
	}
	fake.mu.Lock()
	fake.starts = 0 // 模拟旧活动创建容器后尚未写入终态，原容器已停止。
	fake.mu.Unlock()
	if digest, image, err := p.ResumeBacklogImage(ctx, runID, env); err != nil || digest != oldDigest || image != before {
		t.Fatalf("resumed = %q, %+v, %v, want %q, %+v", digest, image, err, oldDigest, before)
	}
	for _, tc := range []struct {
		name string
		edit func(*backlogDockerFake)
	}{
		{"unrelated run", func(f *backlogDockerFake) { f.labels[backlogOwnerLabel] = "other" }},
		{"wrong environment", func(f *backlogDockerFake) { f.labels[backlogEnvLabel] = "test" }},
		{"missing binary artifact", func(f *backlogDockerFake) { f.labels[backlogBinaryLabel] = artifacts.DigestOf([]byte("missing")) }},
		{"wrong image digest binding", func(f *backlogDockerFake) { f.imageLabels[backlogBinaryLabel] = newDigest }},
		{"wrong executable contents", func(f *backlogDockerFake) { f.archiveBinary = append([]byte{0}, binary[1:]...) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake.mu.Lock()
			fake.starts = 0
			fake.labels[backlogOwnerLabel] = fake.imageLabels[backlogOwnerLabel]
			fake.labels[backlogEnvLabel] = env
			fake.labels[backlogBinaryLabel] = oldDigest
			fake.imageLabels[backlogBinaryLabel] = oldDigest
			fake.archiveBinary = binary
			tc.edit(fake)
			fake.mu.Unlock()
			if digest, image, err := p.ResumeBacklogImage(ctx, runID, env); err == nil || digest != "" || image != (BacklogImageRun{}) {
				t.Fatalf("unverified container reported evidence: %q, %+v, %v", digest, image, err)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.builds != 1 || fake.creates != 1 || fake.starts != 0 || len(fake.deletes) != 0 {
				t.Fatalf("unexpected mutations: builds=%d creates=%d starts=%d deletes=%v", fake.builds, fake.creates, fake.starts, fake.deletes)
			}
		})
	}
}

func TestBacklogDockerPreviewBaseUsesExactNetwork(t *testing.T) {
	var container backlogContainer
	err := json.Unmarshal([]byte(`{
		"State": {"Running":true},
		"NetworkSettings": {
			"Ports": {"8080/tcp":null},
			"Networks": {"demoview":{"NetworkID":"configured-network-id","IPAddress":"172.18.0.9"}}
		}
	}`), &container)
	if err != nil {
		t.Fatal(err)
	}
	run := backlogDockerRun{network: backlogPreviewNetwork{Name: "demoview", ID: "configured-network-id"}}
	got, err := run.previewBase(container)
	if err != nil || got != "http://172.18.0.9:8080" {
		t.Fatalf("preview base = %q, %v", got, err)
	}
}

func compileBacklogDockerFixture(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "service")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", path, src)
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile Linux binary: %v\n%s", err, out)
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

type backlogDockerFake struct {
	t              *testing.T
	binary         []byte
	archiveBinary  []byte
	preview        *httptest.Server
	mu             sync.Mutex
	rootStatus     int
	wrongImage     bool
	createConflict bool
	createResponse func(http.ResponseWriter, *backlogDockerFake)
	buildError     bool
	buildStream    []string
	hostIP         string
	network        string
	imageID        string
	containerID    string
	tag            string
	name           string
	imageLabels    map[string]string
	labels         map[string]string
	builds         int
	creates        int
	nameInspects   int
	starts         int
	probes         []string
	deletes        []string
}

func newBacklogDockerFake(t *testing.T, binary []byte, rootStatus int) *backlogDockerFake {
	t.Helper()
	f := &backlogDockerFake{
		t: t, binary: binary, archiveBinary: binary, rootStatus: rootStatus, hostIP: "127.0.0.1",
		imageID: "sha256:" + strings.Repeat("a", 64), containerID: strings.Repeat("b", 64),
	}
	f.preview = httptest.NewServer(http.HandlerFunc(f.servePreview))
	t.Cleanup(f.preview.Close)
	// macOS 的 Unix socket 路径上限很短，避免嵌套测试名超限。
	socketDir, err := os.MkdirTemp("/tmp", "i3-docker-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socket := filepath.Join(socketDir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(f.serveDocker))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", socket)
	t.Setenv("BACKLOG_RUN_DOCKER_NETWORK", "")
	return f
}

func (f *backlogDockerFake) servePreview(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes = append(f.probes, r.URL.RequestURI())
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		f.t.Errorf("unexpected preview request: %s, auth=%t, cookie=%t", r.Method, r.Header.Get("Authorization") != "", r.Header.Get("Cookie") != "")
	}
	switch r.URL.Path {
	case "/healthz":
		writeBacklogDockerJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case "/records/00000000000000000000000000000000":
		writeBacklogDockerJSON(w, http.StatusNotFound, map[string]string{"error": "记录不存在"})
	case "/":
		if f.rootStatus == http.StatusFound {
			w.Header().Set("Location", "/healthz")
		}
		w.WriteHeader(f.rootStatus)
	default:
		f.t.Errorf("unexpected probe: %s", r.URL.RequestURI())
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *backlogDockerFake) serveDocker(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1.44")
	switch {
	case r.Method == "GET" && path == "/networks/preview":
		writeBacklogDockerJSON(w, 200, map[string]any{"Id": strings.Repeat("c", 64), "Name": "preview", "Driver": "bridge", "Scope": "local", "Internal": true})
	case r.Method == "POST" && path == "/build":
		f.build(w, r)
	case r.Method == "GET" && (path == "/images/"+f.tag+"/json" || path == "/images/"+f.imageID+"/json"):
		writeBacklogDockerJSON(w, 200, map[string]any{
			"Id": f.imageID, "Os": "linux", "Architecture": "arm64",
			"Config": map[string]any{"Labels": f.imageLabels, "Entrypoint": []string{"/service"}, "User": "65532:65532"},
			"RootFS": map[string]any{"Type": "layers", "Layers": []string{"sha256:" + strings.Repeat("d", 64)}},
		})
	case r.Method == "POST" && path == "/containers/create":
		f.create(w, r)
	case r.Method == "GET" && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/json"):
		f.inspectContainer(w, strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/json"))
	case r.Method == "GET" && path == "/containers/"+f.containerID+"/archive" && r.URL.Query().Get("path") == "/service":
		tw := tar.NewWriter(w)
		err := tw.WriteHeader(&tar.Header{Name: "service", Mode: 0o755, Size: int64(len(f.archiveBinary))})
		if err == nil {
			_, err = tw.Write(f.archiveBinary)
		}
		if err == nil {
			err = tw.Close()
		}
		// Archive validation can reject the header and close the socket before the fake finishes sending.
		if err != nil && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.ECONNRESET) {
			f.t.Error(err)
		}
	case r.Method == "POST" && path == "/containers/"+f.containerID+"/start":
		f.starts++
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "DELETE" && path == "/containers/"+f.containerID:
		f.deletes = append(f.deletes, "container")
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "DELETE" && path == "/images/"+f.tag && f.tag != "":
		f.deletes = append(f.deletes, "image")
		writeBacklogDockerJSON(w, 200, []any{})
	default:
		f.t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *backlogDockerFake) build(w http.ResponseWriter, r *http.Request) {
	f.builds++
	q := r.URL.Query()
	f.tag = q.Get("t")
	if f.tag == "" || q.Get("networkmode") != "none" || q.Get("nocache") != "1" || q.Get("platform") != "linux/arm64" || r.Header.Get("X-Registry-Config") != "" {
		f.t.Errorf("uncontrolled build: %s", q)
	}
	context := tar.NewReader(r.Body)
	f.imageLabels = make(map[string]string)
	for _, name := range []string{"Dockerfile", "service"} {
		h, err := context.Next()
		if err != nil || h.Name != name || h.Typeflag != tar.TypeReg {
			f.t.Errorf("invalid build context member %s: %+v, %v", name, h, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		content, err := io.ReadAll(context)
		if err != nil {
			f.t.Error(err)
		}
		if name == "Dockerfile" {
			if !bytes.HasPrefix(content, []byte("FROM scratch\nCOPY service /service\n")) || bytes.Contains(content, []byte("RUN ")) {
				f.t.Errorf("uncontrolled Dockerfile: %s", content)
			}
			for _, line := range strings.Split(string(content), "\n") {
				if key, val, ok := strings.Cut(strings.TrimPrefix(line, "LABEL "), "="); ok && strings.HasPrefix(line, "LABEL ") {
					f.imageLabels[key] = strings.Trim(val, "\"")
				}
			}
		} else if h.Mode != 0o755 || !bytes.Equal(content, f.binary) {
			f.t.Error("image input differs from the executable in the artifact store")
		}
	}
	if _, err := context.Next(); err != io.EOF {
		f.t.Errorf("unexpected member in build context: %v", err)
	}
	enc := json.NewEncoder(w)
	for _, stream := range f.buildStream {
		_ = enc.Encode(map[string]string{"stream": stream})
	}
	_ = enc.Encode(map[string]any{"aux": map[string]string{"ID": f.imageID}})
	if f.buildError {
		_ = enc.Encode(map[string]any{"errorDetail": map[string]string{"message": "build failed"}})
	}
}

func (f *backlogDockerFake) create(w http.ResponseWriter, r *http.Request) {
	f.creates++
	f.name = r.URL.Query().Get("name")
	var req struct {
		Image      string
		Env        []string
		Labels     map[string]string
		HostConfig struct {
			NetworkMode    string
			IpcMode        string
			ReadonlyRootfs bool
			PortBindings   map[string][]map[string]string
			Mounts         []any
			Binds          []string
			Privileged     bool
		}
		NetworkingConfig struct{ EndpointsConfig map[string]map[string]string }
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
	}
	f.labels = req.Labels
	wantEnv := "PORT=8080 ADDR=0.0.0.0:8080 I3_SPEC_DATA_DIR=/dev/shm/i3-spec-data"
	if f.name == "" || req.Image != f.imageID || strings.Join(req.Env, " ") != wantEnv ||
		req.HostConfig.IpcMode != "private" || !req.HostConfig.ReadonlyRootfs ||
		len(req.HostConfig.Mounts) != 0 || len(req.HostConfig.Binds) != 0 || req.HostConfig.Privileged {
		f.t.Errorf("unexpected container config: %+v", req)
	}
	if f.network == "" {
		bindings := req.HostConfig.PortBindings["8080/tcp"]
		if req.HostConfig.NetworkMode != "bridge" || len(bindings) != 1 || bindings[0]["HostIp"] != "127.0.0.1" || bindings[0]["HostPort"] != "" {
			f.t.Errorf("unexpected loopback binding: %+v", req.HostConfig)
		}
	} else if req.HostConfig.NetworkMode != f.network || len(req.HostConfig.PortBindings) != 0 ||
		req.NetworkingConfig.EndpointsConfig[f.network]["NetworkID"] != strings.Repeat("c", 64) {
		f.t.Errorf("unexpected network config: %+v, %+v", req.HostConfig, req.NetworkingConfig)
	}
	if f.createConflict {
		f.labels = nil
		w.WriteHeader(http.StatusConflict)
		return
	}
	if f.createResponse != nil {
		f.createResponse(w, f)
		return
	}
	writeBacklogDockerJSON(w, 201, map[string]string{"Id": f.containerID})
}

func (f *backlogDockerFake) inspectContainer(w http.ResponseWriter, ref string) {
	if !backlogDockerID.MatchString(ref) {
		f.nameInspects++
	}
	if f.name == "" || (ref != f.name && ref != f.containerID) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	image := f.imageID
	if f.wrongImage && f.starts > 0 {
		image = "sha256:" + strings.Repeat("e", 64)
	}
	parsed, _ := url.Parse(f.preview.URL)
	networks := map[string]any{"bridge": map[string]string{}}
	ports := map[string]any{"8080/tcp": []map[string]string{{"HostIp": f.hostIP, "HostPort": parsed.Port()}}}
	mode := "bridge"
	if f.network != "" {
		mode = f.network
		networks = map[string]any{mode: map[string]string{"NetworkID": strings.Repeat("f", 64), "IPAddress": "172.18.0.9"}}
		ports = nil
	}
	writeBacklogDockerJSON(w, 200, map[string]any{
		"Id": f.containerID, "Name": "/" + f.name, "Image": image,
		"Config":          map[string]any{"Labels": f.labels},
		"HostConfig":      map[string]any{"NetworkMode": mode},
		"State":           map[string]bool{"Running": f.starts > 0},
		"NetworkSettings": map[string]any{"Ports": ports, "Networks": networks},
	})
}

func writeBacklogDockerJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
