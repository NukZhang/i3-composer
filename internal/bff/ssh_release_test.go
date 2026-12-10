package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
