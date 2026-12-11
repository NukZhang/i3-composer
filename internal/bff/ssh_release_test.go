package bff

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

type fakeSSHSITClient struct {
	deployFn   func(context.Context, deployer.SSHDeployRequest, []byte) (deployer.SSHDeployResult, error)
	rollbackFn func(context.Context, deployer.SSHRollbackRequest) (deployer.SSHDeployResult, error)
	stopFn     func(context.Context, string) error
}

func (f *fakeSSHSITClient) Deploy(ctx context.Context, req deployer.SSHDeployRequest, payload []byte) (deployer.SSHDeployResult, error) {
	return f.deployFn(ctx, req, payload)
}
func (f *fakeSSHSITClient) Rollback(ctx context.Context, req deployer.SSHRollbackRequest) (deployer.SSHDeployResult, error) {
	return f.rollbackFn(ctx, req)
}
func (f *fakeSSHSITClient) Stop(ctx context.Context, unit string) error {
	if f.stopFn != nil {
		return f.stopFn(ctx, unit)
	}
	return nil
}

func TestSSHSITDeployAndRollbackLifecycle(t *testing.T) {
	const (
		projID = "p1"
		unitID = "pbc-supervision"
		imgA   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		imgB   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)
	activeCommit := ""
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		if activeCommit == "" {
			http.Error(w, "stopped", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitID, "commit": activeCommit})
	}))
	t.Cleanup(target.Close)

	h := newHarness(t)
	registerUnit(t, h.st, unitID)

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())

	jarA := []byte("PK\x03\x04supervision-jar-v1")
	digestA, _, err := pipe.Store.Put(jarA)
	if err != nil {
		t.Fatal(err)
	}
	jarB := []byte("PK\x03\x04supervision-jar-v2")
	digestB, _, err := pipe.Store.Put(jarB)
	if err != nil {
		t.Fatal(err)
	}

	addCommit := func(commit, ver, tag, digest string) {
		t.Helper()
		ctx := t.Context()
		if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "DA", domain.Version{
			T: domain.Code, V: ver, Files: map[string]string{"backend/pom.xml": "<project/>"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, unitID, store.FactCommitCreated, "DA", domain.Commit{
			No: commit, Tree: domain.Tree{domain.Code: ver},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
			"commit": commit, "digest": digest, "binary": true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
			"tag": tag, "commit": commit, "digest": digest, "by": "SA",
		}); err != nil {
			t.Fatal(err)
		}
	}
	addCommit("1.0.1", "1.0.0", "v1.0.0", digestA)

	var lastKind string
	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	srv.Pipe = pipe
	srv.sshSIT = &sshSITTarget{
		env:       "SIT",
		allUnits:  true,
		publicURL: target.URL,
		client: &fakeSSHSITClient{
			deployFn: func(_ context.Context, req deployer.SSHDeployRequest, _ []byte) (deployer.SSHDeployResult, error) {
				lastKind = req.Kind
				activeCommit = req.Commit
				img := imgA
				if req.Commit == "1.0.2" {
					img = imgB
				}
				return deployer.SSHDeployResult{OK: true, ImageDigest: img, URL: target.URL, Container: "i3-sit-app"}, nil
			},
			rollbackFn: func(_ context.Context, req deployer.SSHRollbackRequest) (deployer.SSHDeployResult, error) {
				activeCommit = req.Commit
				return deployer.SSHDeployResult{OK: true, ImageDigest: req.ImageDigest, URL: target.URL, Container: "i3-sit-app"}, nil
			},
			stopFn: func(_ context.Context, _ string) error {
				activeCommit = ""
				return nil
			},
		},
	}

	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)

	// 1. 发布版本 A（JAR）到远端 SIT
	resp1, body1 := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
		map[string]any{"env": "SIT", "mode": "full", "units": []string{unitID}}, RoleSA)
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("release A failed: %d %v", resp1.StatusCode, body1)
	}
	if lastKind != "jar" {
		t.Fatalf("expected payload kind jar, got %q", lastKind)
	}
	remote1, _ := body1["remote"].(map[string]any)
	if remote1["provider"] != "ssh" || remote1["imageDigest"] != imgA {
		t.Fatalf("unexpected remote1: %v", remote1)
	}

	// 2. 发布版本 B，替换版本 A
	addCommit("1.0.2", "1.0.1", "v1.0.1", digestB)
	resp2, body2 := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
		map[string]any{"env": "SIT", "mode": "full", "units": []string{unitID}}, RoleSA)
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("release B failed: %d %v", resp2.StatusCode, body2)
	}
	batch2ID, _ := body2["id"].(string)

	// 3. 对版本 B 发起整批回滚 -> 切回版本 A 镜像并把 B 标为 rolledback
	respRB, bodyRB := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/rollback",
		map[string]any{"id": batch2ID, "note": "回归版本 A"}, RoleSA)
	if respRB.StatusCode != http.StatusOK {
		t.Fatalf("rollback B failed: %d %v", respRB.StatusCode, bodyRB)
	}
	if activeCommit != "1.0.1" {
		t.Fatalf("expected activeCommit restored to 1.0.1, got %q", activeCommit)
	}
	rv, err := srv.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Batches) != 3 || rv.Batches[0].Status != "active" || rv.Batches[0].Remote.ImageDigest != imgA || rv.Batches[1].Status != "rolledback" {
		t.Fatalf("unexpected batches after rollback: %+v", rv.Batches)
	}
}

func TestSSHSITMultiAppPathRoutingAndProbeURL(t *testing.T) {
	const (
		projID = "p1"
		unitA  = "pbc-alpha"
		unitB  = "pbc-beta"
		imgA   = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		imgB   = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		pubURL = "http://58.87.67.254:18082"
	)
	active := map[string]string{}
	// 模拟同机私网探活地址（与公网 publicURL 不同，验证 I3_SSH_SIT_PROBE_URL 生效）。
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/" + unitA + "/healthz":
			if c := active[unitA]; c != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitA, "commit": c})
				return
			}
		case "/app/" + unitB + "/healthz":
			if c := active[unitB]; c != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitB, "commit": c})
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(probeSrv.Close)

	h := newHarness(t)
	_ = h.st.Ensure(t.Context(), projectsLog)
	_, _ = h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "BA", map[string]any{"id": projID, "name": "多应用项目"})
	registerUnit(t, h.st, unitA)
	registerUnit(t, h.st, unitB)

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())

	seed := func(unitID, commit, tag string, raw []byte) {
		t.Helper()
		dig, _, err := pipe.Store.Put(raw)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		_, _ = h.st.Append(ctx, unitID, store.FactArtifactDrafted, "DA", domain.Version{
			T: domain.Code, V: "1.0.0", Files: map[string]string{"backend/pom.xml": "<project/>"},
		})
		_, _ = h.st.Append(ctx, unitID, store.FactCommitCreated, "DA", domain.Commit{
			No: commit, Tree: domain.Tree{domain.Code: "1.0.0"},
		})
		_, _ = h.st.Append(ctx, unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
			"commit": commit, "digest": dig, "binary": true,
		})
		_, _ = h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
			"tag": tag, "commit": commit, "digest": dig, "by": "SA",
		})
	}
	seed(unitA, "1.0.1", "v1.0.0", []byte("PK\x03\x04alpha-jar"))
	seed(unitB, "1.0.1", "v1.0.0", []byte("PK\x03\x04beta-jar"))

	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	srv.Pipe = pipe
	srv.sshSIT = &sshSITTarget{
		env:         "SIT",
		allUnits:    true,
		publicURL:   pubURL,
		probeURL:    probeSrv.URL,
		pathRouting: true,
		client: &fakeSSHSITClient{
			deployFn: func(_ context.Context, req deployer.SSHDeployRequest, _ []byte) (deployer.SSHDeployResult, error) {
				active[req.Unit] = req.Commit
				img := imgA
				if req.Unit == unitB {
					img = imgB
				}
				return deployer.SSHDeployResult{
					OK:          true,
					ImageDigest: img,
					URL:         pubURL + "/app/" + req.Unit + "/",
					Container:   "i3-sit-" + req.Unit,
				}, nil
			},
			stopFn: func(_ context.Context, unit string) error {
				delete(active, unit)
				return nil
			},
		},
	}

	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)

	rA, bA := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
		map[string]any{"env": "SIT", "mode": "full", "units": []string{unitA}}, RoleSA)
	if rA.StatusCode != http.StatusCreated {
		t.Fatalf("deploy A failed: %d %v", rA.StatusCode, bA)
	}
	rB, bB := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
		map[string]any{"env": "SIT", "mode": "full", "units": []string{unitB}}, RoleSA)
	if rB.StatusCode != http.StatusCreated {
		t.Fatalf("deploy B failed: %d %v", rB.StatusCode, bB)
	}

	// 两个新系统必须同时处于 active 且各自拥有独立路由与健康状态。
	rOrch, bOrch := h.doOn(t, api, http.MethodGet, "/api/projects/"+projID+"/orch", nil, RoleSA)
	if rOrch.StatusCode != http.StatusOK {
		t.Fatalf("orch failed: %d %v", rOrch.StatusCode, bOrch)
	}
	live, _ := bOrch["live"].([]any)
	if len(live) != 2 || live[0] != true || live[1] != true {
		t.Fatalf("expected both apps live simultaneously, got live=%v", live)
	}
	batches, _ := bOrch["batches"].([]any)
	firstUnits := batches[0].(map[string]any)["units"].([]any)
	secondUnits := batches[1].(map[string]any)["units"].([]any)
	if firstUnits[0].(map[string]any)["browserUrl"] != pubURL+"/app/"+unitB+"/" {
		t.Fatalf("unexpected unitB browserUrl: %v", firstUnits[0])
	}
	if secondUnits[0].(map[string]any)["browserUrl"] != pubURL+"/app/"+unitA+"/" {
		t.Fatalf("unexpected unitA browserUrl: %v", secondUnits[0])
	}

	// 停机回滚 unitA 不影响 unitB 在线。
	idA, _ := bA["id"].(string)
	rStop, bStop := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/rollback",
		map[string]any{"id": idA, "note": "下线 A"}, RoleSA)
	if rStop.StatusCode != http.StatusOK {
		t.Fatalf("stop rollback A failed: %d %v", rStop.StatusCode, bStop)
	}
	if active[unitA] != "" || active[unitB] != "1.0.1" {
		t.Fatalf("expected unitA stopped and unitB still active, got %v", active)
	}
}

func makeFakeELF64LE(machine uint16, extra []byte) []byte {
	hdr := make([]byte, 20+len(extra))
	hdr[0], hdr[1], hdr[2], hdr[3] = 0x7f, 'E', 'L', 'F'
	hdr[4] = 2 // ELFCLASS64
	hdr[5] = 1 // ELFDATA2LSB
	binary.LittleEndian.PutUint16(hdr[18:20], machine)
	copy(hdr[20:], extra)
	return hdr
}

func TestELFGoArch(t *testing.T) {
	amd64HDR := makeFakeELF64LE(0x003e, []byte("amd64-body"))
	arm64HDR := makeFakeELF64LE(0x00b7, []byte("arm64-body"))
	jarBytes := []byte("PK\x03\x04not-an-elf-jar-archive")
	machoBytes := []byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	elf32Bytes := []byte{0x7f, 'E', 'L', 'F', 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0x3e, 0}
	elfBEBytes := []byte{0x7f, 'E', 'L', 'F', 2, 2, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0x3e}
	unknownMachine := makeFakeELF64LE(0x0003, nil)

	cases := []struct {
		name    string
		data    []byte
		want    string
		wantErr bool
	}{
		{name: "amd64", data: amd64HDR, want: "amd64"},
		{name: "arm64", data: arm64HDR, want: "arm64"},
		{name: "zip_jar", data: jarBytes, wantErr: true},
		{name: "macho", data: machoBytes, wantErr: true},
		{name: "short", data: []byte{0x7f, 'E', 'L', 'F'}, wantErr: true},
		{name: "elf32", data: elf32Bytes, wantErr: true},
		{name: "elf_big_endian", data: elfBEBytes, wantErr: true},
		{name: "unknown_machine", data: unknownMachine, wantErr: true},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := elfGoArchBytes(tc.data)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("elfGoArchBytes(%s): expected error, got %q", tc.name, got)
				}
			} else if err != nil || got != tc.want {
				t.Fatalf("elfGoArchBytes(%s): got (%q, %v), want (%q, nil)", tc.name, got, err, tc.want)
			}

			fp := filepath.Join(dir, tc.name+".bin")
			if err := os.WriteFile(fp, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			gotFile, errFile := elfGoArch(fp)
			if tc.wantErr {
				if errFile == nil {
					t.Fatalf("elfGoArch(%s): expected error, got %q", tc.name, gotFile)
				}
			} else if errFile != nil || gotFile != tc.want {
				t.Fatalf("elfGoArch(%s): got (%q, %v), want (%q, nil)", tc.name, gotFile, errFile, tc.want)
			}
		})
	}

	if _, err := elfGoArch(filepath.Join(dir, "does-not-exist.bin")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestConfigureSSHSITGoArch(t *testing.T) {
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	hostPubRaw, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostPub, err := ssh.NewPublicKey(hostPubRaw)
	if err != nil {
		t.Fatal(err)
	}
	khPath := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(khPath, []byte(knownhosts.Line([]string{"127.0.0.1:22"}, hostPub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	setBaseEnv := func(t *testing.T) {
		t.Helper()
		t.Setenv("I3_SSH_SIT_HOST", "127.0.0.1:22")
		t.Setenv("I3_SSH_SIT_PUBLIC_URL", "http://127.0.0.1:18082")
		t.Setenv("I3_SSH_SIT_KEY_FILE", keyPath)
		t.Setenv("I3_SSH_SIT_KNOWN_HOSTS_FILE", khPath)
		t.Setenv("I3_SSH_SIT_UNITS", "*")
	}

	t.Run("default_amd64", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_GOARCH", "")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT failed: %v", err)
		}
		if srv.sshSIT == nil || srv.sshSIT.TargetGoArch != "amd64" {
			t.Fatalf("expected default TargetGoArch=amd64, got %+v", srv.sshSIT)
		}
	})

	t.Run("override_arm64", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_GOARCH", "ARM64")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT failed: %v", err)
		}
		if srv.sshSIT == nil || srv.sshSIT.TargetGoArch != "arm64" {
			t.Fatalf("expected TargetGoArch=arm64, got %+v", srv.sshSIT)
		}
	})

	t.Run("invalid_arch_rejected", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_GOARCH", "386")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err == nil {
			t.Fatal("expected error for unsupported I3_SSH_SIT_GOARCH")
		}
	})
}

func TestSSHSITGoCrossArchAndSameArchDeploy(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}

	const (
		projID = "p1"
		unitID = "pbc-cross"
		imgA   = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
		imgB   = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	)

	goFiles := map[string]string{
		"go.mod":  "module example.com/pbccross\n\ngo 1.22\n",
		"main.go": "package main\nfunc main() {}\n",
	}

	t.Run("cross_arch_arm64_to_amd64", func(t *testing.T) {
		activeCommit := ""
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" || activeCommit == "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitID, "commit": activeCommit})
		}))
		t.Cleanup(target.Close)

		h := newHarness(t)
		registerUnit(t, h.st, unitID)

		pipe, err := pipeline.New(h.st, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		pipe.Store = artifacts.New(t.TempDir())

		// 模拟在 arm64 宿主机上本地构建产物（EM_AARCH64），并写入本地工作区原生 app.bin。
		arm64Bin, _, err := pipe.BuildGoForTarget(t.Context(), unitID, "1.0.1", goFiles, "linux", "arm64")
		if err != nil {
			t.Fatalf("build arm64 fixture failed: %v", err)
		}
		arm64Digest, _, err := pipe.Store.Put(arm64Bin)
		if err != nil {
			t.Fatal(err)
		}
		nativeBinPath := filepath.Join(pipe.Work, unitID, "1.0.1", "app.bin")
		if err := os.WriteFile(nativeBinPath, arm64Bin, 0o755); err != nil {
			t.Fatal(err)
		}

		ctx := t.Context()
		if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "DA", domain.Version{
			T: domain.Code, V: "1.0.0", Files: goFiles,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, unitID, store.FactCommitCreated, "DA", domain.Commit{
			No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.0"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
			"commit": "1.0.1", "digest": arm64Digest, "binary": true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
			"tag": "v1.0.0", "commit": "1.0.1", "digest": arm64Digest, "by": "SA",
		}); err != nil {
			t.Fatal(err)
		}

		var gotReq deployer.SSHDeployRequest
		var gotPayload []byte
		srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
		srv.Pipe = pipe
		srv.sshSIT = &sshSITTarget{
			env:          "SIT",
			allUnits:     true,
			publicURL:    target.URL,
			TargetGoArch: "amd64",
			client: &fakeSSHSITClient{
				deployFn: func(_ context.Context, req deployer.SSHDeployRequest, payload []byte) (deployer.SSHDeployResult, error) {
					gotReq = req
					gotPayload = append([]byte(nil), payload...)
					activeCommit = req.Commit
					return deployer.SSHDeployResult{OK: true, ImageDigest: imgA, URL: target.URL, Container: "i3-sit-app"}, nil
				},
			},
		}

		api := httptest.NewServer(srv.Handler())
		t.Cleanup(api.Close)

		resp, body := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
			map[string]any{"env": "SIT", "mode": "full", "units": []string{unitID}}, RoleSA)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("cross-arch release failed: %d %v", resp.StatusCode, body)
		}
		if gotReq.Kind != "go" {
			t.Fatalf("expected kind=go, got %q", gotReq.Kind)
		}
		gotArch, err := elfGoArchBytes(gotPayload)
		if err != nil || gotArch != "amd64" {
			t.Fatalf("expected deployed ELF arch=amd64, got (%q, %v)", gotArch, err)
		}
		if wantDigest := artifacts.DigestOf(gotPayload); gotReq.Digest != wantDigest {
			t.Fatalf("deploy request digest mismatch: got %s want %s", gotReq.Digest, wantDigest)
		}
		if gotReq.Digest == arm64Digest {
			t.Fatal("expected cross-compiled amd64 digest to differ from native arm64 digest")
		}

		// 账本批次必须继续锁定原 tag 的原生 digest，不破坏 tag/commit/digest 血缘。
		rv, err := srv.loadReleases(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rv.Batches) != 1 || rv.Batches[0].Units[0].Digest != arm64Digest {
			t.Fatalf("expected ledger batch to lock native digest %s, got %+v", arm64Digest, rv.Batches)
		}

		// 本地原生 app.bin 与产物仓库里的原生产物绝不被覆盖。
		nativeAfter, err := os.ReadFile(nativeBinPath)
		if err != nil || !bytes.Equal(nativeAfter, arm64Bin) {
			t.Fatalf("native app.bin was unexpectedly mutated: err=%v", err)
		}
		storedAfter, err := pipe.Store.Get(arm64Digest)
		if err != nil || !bytes.Equal(storedAfter, arm64Bin) {
			t.Fatalf("stored native artifact was unexpectedly mutated: err=%v", err)
		}
	})

	t.Run("same_arch_skips_recompile", func(t *testing.T) {
		activeCommit := ""
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" || activeCommit == "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitID, "commit": activeCommit})
		}))
		t.Cleanup(target.Close)

		h := newHarness(t)
		registerUnit(t, h.st, unitID)

		pipe, err := pipeline.New(h.st, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		pipe.Store = artifacts.New(t.TempDir())

		// 放入带有效 linux/amd64 ELF 头的产物，故意不放 go.mod：若错误触发重编译则会失败。
		amd64Payload := makeFakeELF64LE(0x003e, []byte("already-amd64-binary"))
		amd64Digest, _, err := pipe.Store.Put(amd64Payload)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		_, _ = h.st.Append(ctx, unitID, store.FactArtifactDrafted, "DA", domain.Version{
			T: domain.Code, V: "1.0.0", Files: map[string]string{"README.md": "no-go-mod"},
		})
		_, _ = h.st.Append(ctx, unitID, store.FactCommitCreated, "DA", domain.Commit{
			No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.0"},
		})
		_, _ = h.st.Append(ctx, unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
			"commit": "1.0.1", "digest": amd64Digest, "binary": true,
		})
		_, _ = h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
			"tag": "v1.0.0", "commit": "1.0.1", "digest": amd64Digest, "by": "SA",
		})

		var gotReq deployer.SSHDeployRequest
		var gotPayload []byte
		srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
		srv.Pipe = pipe
		srv.sshSIT = &sshSITTarget{
			env:       "SIT",
			allUnits:  true,
			publicURL: target.URL,
			// TargetGoArch 留空时默认 amd64，与本地 ELF 一致，不应触发重编译。
			client: &fakeSSHSITClient{
				deployFn: func(_ context.Context, req deployer.SSHDeployRequest, payload []byte) (deployer.SSHDeployResult, error) {
					gotReq = req
					gotPayload = append([]byte(nil), payload...)
					activeCommit = req.Commit
					return deployer.SSHDeployResult{OK: true, ImageDigest: imgB, URL: target.URL, Container: "i3-sit-app"}, nil
				},
			},
		}

		api := httptest.NewServer(srv.Handler())
		t.Cleanup(api.Close)

		resp, body := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
			map[string]any{"env": "SIT", "mode": "full", "units": []string{unitID}}, RoleSA)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("same-arch release failed: %d %v", resp.StatusCode, body)
		}
		if gotReq.Digest != amd64Digest || !bytes.Equal(gotPayload, amd64Payload) {
			t.Fatalf("same-arch release should transfer original payload untouched: got digest %s want %s", gotReq.Digest, amd64Digest)
		}
	})

	t.Run("cross_arch_missing_source_blocks_deploy", func(t *testing.T) {
		h := newHarness(t)
		registerUnit(t, h.st, unitID)

		pipe, err := pipeline.New(h.st, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		pipe.Store = artifacts.New(t.TempDir())

		arm64Payload := makeFakeELF64LE(0x00b7, []byte("arm64-without-source"))
		arm64Digest, _, err := pipe.Store.Put(arm64Payload)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		_, _ = h.st.Append(ctx, unitID, store.FactArtifactDrafted, "DA", domain.Version{
			T: domain.Code, V: "1.0.0", Files: map[string]string{"README.md": "missing-go-mod"},
		})
		_, _ = h.st.Append(ctx, unitID, store.FactCommitCreated, "DA", domain.Commit{
			No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.0"},
		})
		_, _ = h.st.Append(ctx, unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
			"commit": "1.0.1", "digest": arm64Digest, "binary": true,
		})
		_, _ = h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
			"tag": "v1.0.0", "commit": "1.0.1", "digest": arm64Digest, "by": "SA",
		})

		deployed := false
		srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
		srv.Pipe = pipe
		srv.sshSIT = &sshSITTarget{
			env:          "SIT",
			allUnits:     true,
			publicURL:    "http://127.0.0.1:18082",
			TargetGoArch: "amd64",
			client: &fakeSSHSITClient{
				deployFn: func(_ context.Context, _ deployer.SSHDeployRequest, _ []byte) (deployer.SSHDeployResult, error) {
					deployed = true
					return deployer.SSHDeployResult{OK: true}, nil
				},
			},
		}

		api := httptest.NewServer(srv.Handler())
		t.Cleanup(api.Close)

		resp, _ := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
			map[string]any{"env": "SIT", "mode": "full", "units": []string{unitID}}, RoleSA)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 when cross-arch source missing, got %d", resp.StatusCode)
		}
		if deployed {
			t.Fatal("Deploy must not be invoked when cross-arch source reconstruction fails")
		}
	})
}
