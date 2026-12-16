package bff

import (
	"archive/zip"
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
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/specgen"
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
	srv.setSSHTarget(&sshSITTarget{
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
	})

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
	srv.setSSHTarget(&sshSITTarget{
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
	})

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
		if srv.sshTarget("SIT") == nil || srv.sshTarget("SIT").TargetGoArch != "amd64" {
			t.Fatalf("expected default TargetGoArch=amd64, got %+v", srv.sshTarget("SIT"))
		}
	})

	t.Run("override_arm64", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_GOARCH", "ARM64")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT failed: %v", err)
		}
		if srv.sshTarget("SIT") == nil || srv.sshTarget("SIT").TargetGoArch != "arm64" {
			t.Fatalf("expected TargetGoArch=arm64, got %+v", srv.sshTarget("SIT"))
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
		srv.setSSHTarget(&sshSITTarget{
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
		})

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
		srv.setSSHTarget(&sshSITTarget{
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
		})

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
		srv.setSSHTarget(&sshSITTarget{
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
		})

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

func makeZipBytes(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestClassifySSHSITArtifactKind(t *testing.T) {
	nodePlan := domain.NodeExecutionPlan()
	nodeZip := makeZipBytes(t, map[string]string{
		"package.json": `{"type":"module"}`,
		"src/main.js":  `console.error("listen=0.0.0.0:8080");`,
	})
	springBootJar := makeZipBytes(t, map[string]string{
		"META-INF/MANIFEST.MF":         "Manifest-Version: 1.0\n",
		"BOOT-INF/classes/App.class":   "cafe",
		"BOOT-INF/lib/spring-core.jar": "jar",
	})
	fatJarWithPackageJSON := makeZipBytes(t, map[string]string{
		"package.json":               `{"name":"embedded-frontend"}`,
		"META-INF/MANIFEST.MF":       "Manifest-Version: 1.0\n",
		"BOOT-INF/classes/App.class": "cafe",
	})
	bootInfOnlyJar := makeZipBytes(t, map[string]string{
		"BOOT-INF/classes/App.class": "cafe",
	})
	genericZip := makeZipBytes(t, map[string]string{
		"README.txt": "unknown zip contents",
	})
	elfBin := makeFakeELF64LE(0x003e, []byte("go-binary"))

	cases := []struct {
		name    string
		unit    store.ReleaseUnit
		payload []byte
		want    string
	}{
		{
			name:    "node_by_execution_plan",
			unit:    store.ReleaseUnit{ID: "pbc-ts", Kind: "pbc", Binary: true, Execution: &nodePlan},
			payload: nodeZip,
			want:    "node",
		},
		{
			name:    "node_zip_without_execution_plan",
			unit:    store.ReleaseUnit{ID: "pbc-ts-legacy", Kind: "pbc", Binary: true},
			payload: nodeZip,
			want:    "node",
		},
		{
			name:    "spring_boot_jar_zip",
			unit:    store.ReleaseUnit{ID: "pbc-java", Kind: "pbc", Binary: true},
			payload: springBootJar,
			want:    "jar",
		},
		{
			name:    "fat_jar_containing_package_json_prefers_jar",
			unit:    store.ReleaseUnit{ID: "pbc-java-web", Kind: "pbc", Binary: true},
			payload: fatJarWithPackageJSON,
			want:    "jar",
		},
		{
			name:    "boot_inf_only_jar",
			unit:    store.ReleaseUnit{ID: "pbc-java-boot", Kind: "pbc", Binary: true},
			payload: bootInfOnlyJar,
			want:    "jar",
		},
		{
			name:    "generic_zip_fallback_to_jar",
			unit:    store.ReleaseUnit{ID: "pbc-zip", Kind: "pbc", Binary: true},
			payload: genericZip,
			want:    "jar",
		},
		{
			name:    "corrupt_zip_magic_fallback_to_jar",
			unit:    store.ReleaseUnit{ID: "pbc-raw-jar", Kind: "pbc", Binary: true},
			payload: []byte("PK\x03\x04truncated-jar"),
			want:    "jar",
		},
		{
			name:    "elf_binary_classified_as_go",
			unit:    store.ReleaseUnit{ID: "pbc-go", Kind: "pbc", Binary: true},
			payload: elfBin,
			want:    "go",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifySSHSITArtifactKind(tc.unit, tc.payload); got != tc.want {
				t.Fatalf("classifySSHSITArtifactKind(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestConfigureSSHSITDataStoreAndDapr(t *testing.T) {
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

	t.Run("defaults_mysql_and_dapr_true", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_DATA_STORE", "")
		t.Setenv("I3_SSH_SIT_DAPR", "")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT failed: %v", err)
		}
		if srv.sshTarget("SIT").DataStore != "mysql" || !srv.sshTarget("SIT").DaprEnabled {
			t.Fatalf("expected defaults DataStore=mysql DaprEnabled=true, got %+v", srv.sshTarget("SIT"))
		}
	})

	for _, ds := range []string{"mysql", "postgres", "redis", "sqlite", "none"} {
		t.Run("override_datastore_"+ds, func(t *testing.T) {
			setBaseEnv(t)
			t.Setenv("I3_SSH_SIT_DATA_STORE", strings.ToUpper(ds))
			srv := &Server{}
			if err := srv.ConfigureSSHSIT(); err != nil {
				t.Fatalf("ConfigureSSHSIT(%s) failed: %v", ds, err)
			}
			if srv.sshTarget("SIT").DataStore != ds {
				t.Fatalf("expected DataStore=%q, got %q", ds, srv.sshTarget("SIT").DataStore)
			}
		})
	}

	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"false", false},
		{"0", false},
		{"NO", false},
		{"off", false},
		{"true", true},
		{"1", true},
		{"yes", true},
		{"ON", true},
	} {
		t.Run("override_dapr_"+tc.raw, func(t *testing.T) {
			setBaseEnv(t)
			t.Setenv("I3_SSH_SIT_DAPR", tc.raw)
			srv := &Server{}
			if err := srv.ConfigureSSHSIT(); err != nil {
				t.Fatalf("ConfigureSSHSIT(dapr=%s) failed: %v", tc.raw, err)
			}
			if srv.sshTarget("SIT").DaprEnabled != tc.want {
				t.Fatalf("expected DaprEnabled=%v for %q, got %v", tc.want, tc.raw, srv.sshTarget("SIT").DaprEnabled)
			}
		})
	}

	t.Run("invalid_datastore_rejected", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_DATA_STORE", "mongodb")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err == nil {
			t.Fatal("expected error for unsupported I3_SSH_SIT_DATA_STORE")
		}
	})

	t.Run("invalid_dapr_rejected", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("I3_SSH_SIT_DAPR", "maybe")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err == nil {
			t.Fatal("expected error for invalid I3_SSH_SIT_DAPR")
		}
	})
}

func TestSSHSITTypeScriptUnitReleaseAndDataStoreDaprForwarding(t *testing.T) {
	const (
		projID = "p1"
		unitID = "pbc-ts-visitor"
		imgA   = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	)

	activeCommit := ""
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/"+unitID+"/healthz" || activeCommit == "" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unitID, "commit": activeCommit})
	}))
	t.Cleanup(target.Close)

	h := newHarness(t)
	_ = h.st.Ensure(t.Context(), projectsLog)
	_, _ = h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "BA", map[string]any{"id": projID, "name": "TS项目"})
	registerUnit(t, h.st, unitID)

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())

	nodeZip := makeZipBytes(t, map[string]string{
		"package.json": `{"type":"module"}` + "\n",
		"src/main.js":  `console.error("listen=0.0.0.0:8080");`,
	})
	nodeDigest, _, err := pipe.Store.Put(nodeZip)
	if err != nil {
		t.Fatal(err)
	}

	plan := domain.NodeExecutionPlan()
	ctx := t.Context()
	if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "DA", domain.Version{
		T: domain.Code, V: "1.0.0", Files: map[string]string{"tsconfig.json": "{}", "src/main.ts": "export {};"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactCommitCreated, "DA", domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.0"}, Execution: &plan,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactBuildSucceeded, "x-ops", map[string]any{
		"commit": "1.0.1", "digest": nodeDigest, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1", "digest": nodeDigest, "by": "SA",
	}); err != nil {
		t.Fatal(err)
	}

	// 通过真实 ConfigureSSHSIT 走一遍 I3_SSH_SIT_DATA_STORE 与 I3_SSH_SIT_DAPR 解析，再注入 fake client。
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

	t.Setenv("I3_SSH_SIT_HOST", "127.0.0.1:22")
	t.Setenv("I3_SSH_SIT_PUBLIC_URL", target.URL)
	t.Setenv("I3_SSH_SIT_ROUTING", "path")
	t.Setenv("I3_SSH_SIT_KEY_FILE", keyPath)
	t.Setenv("I3_SSH_SIT_KNOWN_HOSTS_FILE", khPath)
	t.Setenv("I3_SSH_SIT_UNITS", "*")
	t.Setenv("I3_SSH_SIT_DATA_STORE", "postgres")
	t.Setenv("I3_SSH_SIT_DAPR", "true")

	var gotReq deployer.SSHDeployRequest
	var gotPayload []byte
	stoppedUnit := ""

	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	srv.Pipe = pipe
	if err := srv.ConfigureSSHSIT(); err != nil {
		t.Fatalf("ConfigureSSHSIT failed: %v", err)
	}
	srv.sshTarget("SIT").client = &fakeSSHSITClient{
		deployFn: func(_ context.Context, req deployer.SSHDeployRequest, payload []byte) (deployer.SSHDeployResult, error) {
			gotReq = req
			gotPayload = append([]byte(nil), payload...)
			activeCommit = req.Commit
			return deployer.SSHDeployResult{
				OK:          true,
				ImageDigest: imgA,
				URL:         target.URL + "/app/" + req.Unit + "/",
				Container:   "i3-sit-" + req.Unit,
			}, nil
		},
		stopFn: func(_ context.Context, unit string) error {
			stoppedUnit = unit
			activeCommit = ""
			return nil
		},
	}

	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)

	// 1. 发布 TypeScript 单元到远端 SSH SIT
	resp, body := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/release",
		map[string]any{"env": "SIT", "mode": "full", "units": []string{unitID}}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("TS SSH SIT release failed: %d %v", resp.StatusCode, body)
	}
	if gotReq.Kind != "node" {
		t.Fatalf("expected kind=node, got %q", gotReq.Kind)
	}
	if gotReq.DataStore != "postgres" {
		t.Fatalf("expected dataStore=postgres, got %q", gotReq.DataStore)
	}
	if gotReq.Dapr == nil || !*gotReq.Dapr {
		t.Fatalf("expected dapr=true, got %v", gotReq.Dapr)
	}
	if gotReq.Digest != nodeDigest || !bytes.Equal(gotPayload, nodeZip) {
		t.Fatalf("expected node-zip-v1 payload untouched, got digest=%q len=%d", gotReq.Digest, len(gotPayload))
	}

	// 2. 验证未知 Execution 方案仍被排除在 SSH SIT 之外
	unknownExec := &domain.ExecutionPlan{Executor: "unknown-runtime-v9"}
	if srv.sshTarget("SIT").includes("SIT", []store.ReleaseUnit{{ID: unitID, Kind: "pbc", Binary: true, Execution: unknownExec}}) {
		t.Fatal("unsupported Execution executor must not be included by sshSITTarget")
	}

	// 3. 验证首发回滚可正常停止远端 TypeScript 容器
	batchID, _ := body["id"].(string)
	rbResp, rbBody := h.doOn(t, api, http.MethodPost, "/api/projects/"+projID+"/orch/rollback",
		map[string]any{"id": batchID, "note": "下线 TS 测试"}, RoleSA)
	if rbResp.StatusCode != http.StatusOK || stoppedUnit != unitID {
		t.Fatalf("TS SSH SIT rollback failed: %d %v stopped=%q", rbResp.StatusCode, rbBody, stoppedUnit)
	}
}

func TestSpecgenNodeMainTSAcceptsAllInterfacesAndLoopback(t *testing.T) {
	required := true
	spec := domain.ServiceSpec{
		Entity: "访客",
		Fields: []domain.SpecField{
			{Name: "visitor", Label: "访客", Kind: "text", Required: &required},
		},
		Scenarios: []domain.SpecScenario{
			{ID: "AC-01", Title: "登记", Given: "已就绪", When: "提交", Then: "成功", Action: "register", Input: map[string]string{"visitor": "张三"}, ExpectedStatus: http.StatusCreated},
		},
	}
	files, err := specgen.Files(spec, domain.NodeLayeredV1)
	if err != nil {
		t.Fatalf("specgen.Files(NodeLayeredV1) failed: %v", err)
	}
	mainTS := files["src/main.ts"]
	if mainTS == "" {
		t.Fatal("missing generated src/main.ts")
	}

	reExtract := regexp.MustCompile(`/(\^\([^/]+\)\$)/\.exec\(process\.env\.ADDR`)
	m := reExtract.FindStringSubmatch(mainTS)
	if len(m) != 2 {
		t.Fatalf("expected ADDR validation regex in src/main.ts, got:\n%s", mainTS)
	}
	addrRE, err := regexp.Compile(m[1])
	if err != nil {
		t.Fatalf("invalid regex %q in src/main.ts: %v", m[1], err)
	}
	for _, valid := range []string{"127.0.0.1:0", "127.0.0.1:8080", "0.0.0.0:0", "0.0.0.0:8080"} {
		if !addrRE.MatchString(valid) {
			t.Fatalf("ADDR regex %q must accept %q", m[1], valid)
		}
	}
	for _, invalid := range []string{"192.168.1.1:8080", "10.0.0.1:8080", "localhost:8080", ":8080", "0.0.0.0:abc", "0.0.0.0"} {
		if addrRE.MatchString(invalid) {
			t.Fatalf("ADDR regex %q must reject %q", m[1], invalid)
		}
	}

	// 若本机安装了 node，真实执行 main.ts 的 ADDR 绑定与 listen= 输出逻辑，验证 0.0.0.0:0 与 127.0.0.1:0 均可绑定。
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		return
	}
	script := `
import { createServer } from 'node:http';
const addr = ` + "/" + m[1] + "/" + `.exec(process.env.ADDR ?? '127.0.0.1:0');
if (!addr) throw new Error('bad addr');
const server = createServer((_req, res) => { res.end('ok'); });
server.listen(Number(addr[2]), addr[1], () => {
  const actual = server.address();
  if (actual && typeof actual !== 'string') console.error('listen=' + addr[1] + ':' + actual.port);
  server.close();
});
`
	for _, bind := range []struct {
		addr   string
		prefix string
	}{
		{"0.0.0.0:0", "listen=0.0.0.0:"},
		{"127.0.0.1:0", "listen=127.0.0.1:"},
	} {
		cmd := exec.Command(nodeBin, "--input-type=module", "-e", script)
		cmd.Env = append(os.Environ(), "ADDR="+bind.addr)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), bind.prefix) {
			t.Fatalf("node bind %s failed: err=%v out=%s", bind.addr, err, out)
		}
	}
	badCmd := exec.Command(nodeBin, "--input-type=module", "-e", script)
	badCmd.Env = append(os.Environ(), "ADDR=10.0.0.1:8080")
	if out, err := badCmd.CombinedOutput(); err == nil {
		t.Fatalf("node bind 10.0.0.1:8080 should fail, got out=%s", out)
	}
}
