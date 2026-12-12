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
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/wf"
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

func TestBacklogPreviewVolumeNameDeterministic(t *testing.T) {
	volPattern := regexp.MustCompile(`^i3-preview-data-[0-9a-f]{16}$`)

	v1 := backlogPreviewVolumeName("ledger-a/", "unit-fee", "dev")
	v2 := backlogPreviewVolumeName("ledger-a/", "unit-fee", "dev")
	if v1 != v2 || !volPattern.MatchString(v1) {
		t.Fatalf("volume name not deterministic or invalid format: %q vs %q", v1, v2)
	}
	if diffUnit := backlogPreviewVolumeName("ledger-a/", "unit-order", "dev"); diffUnit == v1 || !volPattern.MatchString(diffUnit) {
		t.Fatalf("different unitID should produce different volume name: %q vs %q", diffUnit, v1)
	}
	if diffEnv := backlogPreviewVolumeName("ledger-a/", "unit-fee", "test"); diffEnv == v1 || !volPattern.MatchString(diffEnv) {
		t.Fatalf("different env should produce different volume name: %q vs %q", diffEnv, v1)
	}
	if diffLedger := backlogPreviewVolumeName("ledger-b/", "unit-fee", "dev"); diffLedger == v1 || !volPattern.MatchString(diffLedger) {
		t.Fatalf("different ledgerPrefix should produce different volume name: %q vs %q", diffLedger, v1)
	}

	// 同 (ledgerPrefix, unitID, env) 在不同 runKey 下必须生成完全相同的持久化卷名。
	binary := compileBacklogDockerFixture(t)
	_ = newBacklogDockerFake(t, binary, http.StatusOK)
	ctx := wf.WithBacklogDockerScope(t.Context(), "ledger-a/", "unit-fee")
	runA, err := backlogDockerRunFor(ctx, "run-v1", "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	defer runA.engine.client.CloseIdleConnections()
	runB, err := backlogDockerRunFor(ctx, "run-v2", "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	defer runB.engine.client.CloseIdleConnections()
	if runA.name == runB.name {
		t.Fatalf("different runKeys should have distinct container names: %q", runA.name)
	}
	if runA.volumeName != v1 || runB.volumeName != v1 {
		t.Fatalf("same (ledgerPrefix, unitID, env) across different runKeys must share volume: runA=%q runB=%q want=%q", runA.volumeName, runB.volumeName, v1)
	}
}

func TestStartBacklogImagePersistentVolumeAndGracefulUpgrade(t *testing.T) {
	binary := compileBacklogDockerFixture(t)
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	digestV1, _, err := p.Store.Put(binary)
	if err != nil {
		t.Fatal(err)
	}
	digestV2, _, err := p.Store.Put(append(bytes.Clone(binary), 0))
	if err != nil {
		t.Fatal(err)
	}

	fake := newBacklogDockerFake(t, binary, http.StatusOK)
	ctx := wf.WithBacklogDockerScope(t.Context(), "ledger-a/", "unit-fee")
	wantVol := backlogPreviewVolumeName("ledger-a/", "unit-fee", "dev")

	// 1. 首次启动 v1：验证持久化卷创建、/data 挂载、只读根文件系统及标准化环境变量。
	v1Run, err := p.StartBacklogImage(ctx, "run-v1", "dev", digestV1)
	if err != nil {
		t.Fatal(err)
	}
	if v1Run.ContainerID != fake.containerID {
		t.Fatalf("v1 container = %q, want %q", v1Run.ContainerID, fake.containerID)
	}
	fake.mu.Lock()
	if len(fake.volumes) != 1 || fake.volumes[wantVol] == nil {
		fake.mu.Unlock()
		t.Fatalf("expected persistent volume %q created, got %v", wantVol, fake.volumes)
	}
	volLabels := fake.volumes[wantVol]
	if volLabels[backlogManagedLabel] != "true" || volLabels[backlogUnitLabel] != "unit-fee" ||
		volLabels[backlogUnitEnvLabel] != "dev" || volLabels[backlogLedgerLabel] != "ledger-a/" {
		fake.mu.Unlock()
		t.Fatalf("unexpected volume labels: %v", volLabels)
	}
	if fake.lastMountSource != wantVol || fake.lastMountTarget != "/data" || fake.lastMountType != "volume" || fake.lastMountReadOnly {
		fake.mu.Unlock()
		t.Fatalf("unexpected mount: type=%q source=%q target=%q ro=%v", fake.lastMountType, fake.lastMountSource, fake.lastMountTarget, fake.lastMountReadOnly)
	}
	wantEnv := "PORT=8080 ADDR=0.0.0.0:8080 I3_SPEC_DATA_DIR=/data I3_DATA_DIR=/data I3_UNIT_ID=unit-fee"
	if gotEnv := strings.Join(fake.lastEnv, " "); gotEnv != wantEnv {
		fake.mu.Unlock()
		t.Fatalf("env = %q, want %q", gotEnv, wantEnv)
	}

	// 2. 升级到 v2：旧容器 v1 在运行，同时存在其他账本与其他单元的容器作为干扰项。
	oldV1ID := fake.containerID
	oldV1Name := "/" + fake.name
	otherLedgerID := strings.Repeat("1", 64)
	otherUnitID := strings.Repeat("2", 64)
	fake.oldContainers = []backlogContainerSummary{
		{
			ID: oldV1ID, Names: []string{oldV1Name},
			Labels: map[string]string{
				backlogManagedLabel: "true", backlogUnitLabel: "unit-fee",
				backlogUnitEnvLabel: "dev", backlogLedgerLabel: "ledger-a/",
			},
		},
		{
			ID: otherLedgerID, Names: []string{"/i3-backlog-dev-otherledger"},
			Labels: map[string]string{
				backlogManagedLabel: "true", backlogUnitLabel: "unit-fee",
				backlogUnitEnvLabel: "dev", backlogLedgerLabel: "ledger-b/",
			},
		},
		{
			ID: otherUnitID, Names: []string{"/i3-backlog-dev-otherunit"},
			Labels: map[string]string{
				backlogManagedLabel: "true", backlogUnitLabel: "unit-order",
				backlogUnitEnvLabel: "dev", backlogLedgerLabel: "ledger-a/",
			},
		},
	}
	v2ContainerID := strings.Repeat("9", 64)
	fake.binary = append(bytes.Clone(binary), 0)
	fake.archiveBinary = fake.binary
	fake.containerID = v2ContainerID
	fake.imageID = "sha256:" + strings.Repeat("8", 64)
	fake.name = ""
	fake.starts = 0
	fake.events = nil
	fake.mu.Unlock()

	v2Run, err := p.StartBacklogImage(ctx, "run-v2", "dev", digestV2)
	if err != nil {
		t.Fatal(err)
	}
	if v2Run.ContainerID != v2ContainerID {
		t.Fatalf("v2 container = %q, want %q", v2Run.ContainerID, v2ContainerID)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.lastMountSource != wantVol {
		t.Fatalf("v2 must reuse the exact same volume %q, got %q", wantVol, fake.lastMountSource)
	}
	// 验证顺序：先对旧容器 stop?t=15，再非强制删除旧容器，最后才 create 并 start 新容器；绝不删卷，也不动其他账本/单元容器。
	stopEvt := "stop:" + oldV1ID + ":t=15"
	delEvt := "delete:" + oldV1ID + ":force=false"
	createEvt := "create:" + v2ContainerID
	stopIdx := slices.Index(fake.events, stopEvt)
	delIdx := slices.Index(fake.events, delEvt)
	createIdx := slices.Index(fake.events, createEvt)
	if stopIdx < 0 || delIdx < 0 || createIdx < 0 || !(stopIdx < delIdx && delIdx < createIdx) {
		t.Fatalf("expected order [%s -> %s -> %s], got events=%v", stopEvt, delEvt, createEvt, fake.events)
	}
	for _, ev := range fake.events {
		if strings.Contains(ev, otherLedgerID) || strings.Contains(ev, otherUnitID) {
			t.Fatalf("unexpectedly touched unrelated container: %s (all=%v)", ev, fake.events)
		}
	}
	if fake.volumeDeletes != 0 {
		t.Fatalf("persistent volume must never be deleted, got %d deletes", fake.volumeDeletes)
	}
}

func TestGracefulRemoveContainerFallsBackToForceOnlyOnDeleteFailure(t *testing.T) {
	binary := compileBacklogDockerFixture(t)
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	digest, _, err := p.Store.Put(binary)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("normal failure cleanup stops gracefully and deletes without force", func(t *testing.T) {
		fake := newBacklogDockerFake(t, binary, http.StatusBadGateway)
		if _, err := p.StartBacklogImage(t.Context(), "run-clean", "dev", digest); err == nil {
			t.Fatal("expected preview failure")
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		stopEvt := "stop:" + fake.containerID + ":t=15"
		delEvt := "delete:" + fake.containerID + ":force=false"
		if !slices.Contains(fake.events, stopEvt) || !slices.Contains(fake.events, delEvt) {
			t.Fatalf("expected graceful stop + non-force delete, got events=%v", fake.events)
		}
		if fake.volumeDeletes != 0 {
			t.Fatalf("volume must not be deleted on failure cleanup")
		}
	})

	t.Run("falls back to force=1 only when non-force delete fails", func(t *testing.T) {
		fake := newBacklogDockerFake(t, binary, http.StatusBadGateway)
		fake.mu.Lock()
		fake.failNonForceDelete = true
		fake.mu.Unlock()
		if _, err := p.StartBacklogImage(t.Context(), "run-force", "dev", digest); err == nil {
			t.Fatal("expected preview failure")
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		stopEvt := "stop:" + fake.containerID + ":t=15"
		forceEvt := "delete:" + fake.containerID + ":force=true"
		if !slices.Contains(fake.events, stopEvt) || !slices.Contains(fake.events, forceEvt) {
			t.Fatalf("expected graceful stop + force fallback, got events=%v", fake.events)
		}
		if fake.volumeDeletes != 0 {
			t.Fatalf("volume must not be deleted on force fallback cleanup")
		}
	})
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
	t                  *testing.T
	binary             []byte
	archiveBinary      []byte
	preview            *httptest.Server
	mu                 sync.Mutex
	rootStatus         int
	wrongImage         bool
	createConflict     bool
	createResponse     func(http.ResponseWriter, *backlogDockerFake)
	buildError         bool
	buildStream        []string
	hostIP             string
	network            string
	imageID            string
	containerID        string
	tag                string
	name               string
	imageLabels        map[string]string
	labels             map[string]string
	volumes            map[string]map[string]string
	oldContainers      []backlogContainerSummary
	failNonForceDelete bool
	lastEnv            []string
	lastMountType      string
	lastMountSource    string
	lastMountTarget    string
	lastMountReadOnly  bool
	builds             int
	creates            int
	nameInspects       int
	starts             int
	volumeDeletes      int
	probes             []string
	deletes            []string
	events             []string
}

func newBacklogDockerFake(t *testing.T, binary []byte, rootStatus int) *backlogDockerFake {
	t.Helper()
	f := &backlogDockerFake{
		t: t, binary: binary, archiveBinary: binary, rootStatus: rootStatus, hostIP: "127.0.0.1",
		imageID: "sha256:" + strings.Repeat("a", 64), containerID: strings.Repeat("b", 64),
		volumes: make(map[string]map[string]string),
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
			"RootFS": map[string]any{"Type": "layers", "Layers": []string{"sha256:" + strings.Repeat("d", 64), "sha256:" + strings.Repeat("e", 64)}},
		})
	case r.Method == "POST" && path == "/volumes/create":
		f.createVolume(w, r)
	case r.Method == "DELETE" && strings.HasPrefix(path, "/volumes/"):
		f.volumeDeletes++
		f.t.Errorf("persistent volume must never be deleted: %s", r.URL)
		w.WriteHeader(http.StatusForbidden)
	case r.Method == "GET" && path == "/containers/json":
		f.listContainers(w, r)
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
		f.events = append(f.events, "start:"+f.containerID)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "POST" && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/stop"):
		f.stopContainer(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/stop"))
	case r.Method == "DELETE" && strings.HasPrefix(path, "/containers/"):
		f.deleteContainer(w, r, strings.TrimPrefix(path, "/containers/"))
	case r.Method == "DELETE" && path == "/images/"+f.tag && f.tag != "":
		f.deletes = append(f.deletes, "image")
		writeBacklogDockerJSON(w, 200, []any{})
	default:
		f.t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *backlogDockerFake) createVolume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string
		Labels map[string]string
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(req.Name, backlogVolumePrefix) || req.Labels[backlogManagedLabel] != "true" ||
		req.Labels[backlogUnitLabel] == "" || req.Labels[backlogUnitEnvLabel] == "" {
		f.t.Errorf("unexpected volume create request: %+v", req)
	}
	f.volumes[req.Name] = req.Labels
	f.events = append(f.events, "volume:"+req.Name)
	writeBacklogDockerJSON(w, http.StatusCreated, map[string]any{"Name": req.Name, "Labels": req.Labels})
}

func (f *backlogDockerFake) listContainers(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("all") != "1" {
		f.t.Errorf("listContainers must query all=1: %s", r.URL)
	}
	var filters map[string][]string
	if raw := r.URL.Query().Get("filters"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			f.t.Errorf("invalid container list filters: %v", err)
		}
	}
	var matched []backlogContainerSummary
	for _, c := range f.oldContainers {
		ok := true
		for _, expr := range filters["label"] {
			k, v, hasEq := strings.Cut(expr, "=")
			if hasEq && c.Labels[k] != v {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, c)
		}
	}
	if matched == nil {
		matched = []backlogContainerSummary{}
	}
	writeBacklogDockerJSON(w, http.StatusOK, matched)
}

func (f *backlogDockerFake) stopContainer(w http.ResponseWriter, r *http.Request, id string) {
	tParam := r.URL.Query().Get("t")
	if tParam != "15" {
		f.t.Errorf("container stop must pass t=15, got %q", tParam)
	}
	f.events = append(f.events, "stop:"+id+":t="+tParam)
	if id == f.containerID || f.hasOldContainer(id) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *backlogDockerFake) deleteContainer(w http.ResponseWriter, r *http.Request, id string) {
	if v := r.URL.Query().Get("v"); v != "" && v != "0" && v != "false" {
		f.t.Errorf("container delete must never remove volumes (v=%q)", v)
	}
	forced := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if !forced && f.failNonForceDelete {
		w.WriteHeader(http.StatusConflict)
		return
	}
	f.events = append(f.events, "delete:"+id+":force="+strings.ToLower(map[bool]string{true: "true", false: "false"}[forced]))
	if id == f.containerID {
		f.deletes = append(f.deletes, "container")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if f.hasOldContainer(id) {
		f.oldContainers = slices.DeleteFunc(f.oldContainers, func(c backlogContainerSummary) bool { return c.ID == id })
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *backlogDockerFake) hasOldContainer(id string) bool {
	for _, c := range f.oldContainers {
		if c.ID == id {
			return true
		}
	}
	return false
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
			wantPrefix := []byte("FROM scratch\nCOPY service /service\nCOPY --chown=65532:65532 data /data\n")
			if !bytes.HasPrefix(content, wantPrefix) || bytes.Contains(content, []byte("RUN ")) || bytes.Contains(content, []byte("VOLUME ")) {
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
	dirHeader, err := context.Next()
	if err != nil || dirHeader.Name != "data/" || dirHeader.Typeflag != tar.TypeDir {
		f.t.Errorf("expected data/ directory entry in build context: %+v, %v", dirHeader, err)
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
			CapDrop        []string
			SecurityOpt    []string
			PortBindings   map[string][]map[string]string
			Mounts         []struct {
				Type     string
				Source   string
				Target   string
				ReadOnly bool
			}
			Binds      []string
			Privileged bool
		}
		NetworkingConfig struct{ EndpointsConfig map[string]map[string]string }
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
	}
	f.labels = req.Labels
	f.lastEnv = req.Env
	unitLabel := req.Labels[backlogUnitLabel]
	wantEnv := "PORT=8080 ADDR=0.0.0.0:8080 I3_SPEC_DATA_DIR=/data I3_DATA_DIR=/data I3_UNIT_ID=" + unitLabel
	if len(req.HostConfig.Mounts) == 1 {
		m := req.HostConfig.Mounts[0]
		f.lastMountType, f.lastMountSource, f.lastMountTarget, f.lastMountReadOnly = m.Type, m.Source, m.Target, m.ReadOnly
	}
	if f.name == "" || req.Image != f.imageID || unitLabel == "" ||
		req.Labels[backlogManagedLabel] != "true" || req.Labels[backlogUnitEnvLabel] == "" ||
		strings.Join(req.Env, " ") != wantEnv ||
		req.HostConfig.IpcMode != "private" || !req.HostConfig.ReadonlyRootfs ||
		!slices.Equal(req.HostConfig.CapDrop, []string{"ALL"}) ||
		!slices.Equal(req.HostConfig.SecurityOpt, []string{"no-new-privileges"}) ||
		len(req.HostConfig.Mounts) != 1 || req.HostConfig.Mounts[0].Type != "volume" ||
		req.HostConfig.Mounts[0].Target != "/data" || req.HostConfig.Mounts[0].ReadOnly ||
		!strings.HasPrefix(req.HostConfig.Mounts[0].Source, backlogVolumePrefix) ||
		len(req.HostConfig.Binds) != 0 || req.HostConfig.Privileged {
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
	f.events = append(f.events, "create:"+f.containerID)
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
