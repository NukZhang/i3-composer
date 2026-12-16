package bff

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

// 多环境远端目标与跨环境汇总、晋级（Gitee #IL2RJ0）。

// registerUnitInProject 登记一个属于某个项目的单元（kind 与 proj 都要有，编排与汇总按项目过滤）。
func registerUnitInProject(t *testing.T, st *store.Store, id, kind, proj string) {
	t.Helper()
	ctx := t.Context()
	if err := st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": id, "name": id, "kind": kind, "proj": proj,
	}); err != nil {
		t.Fatal(err)
	}
}

// sshTestKeyFiles 造一对临时私钥与 known_hosts，供 ConfigureSSHSIT 通过配置校验。
func sshTestKeyFiles(t *testing.T) (keyPath, khPath string) {
	t.Helper()
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath = filepath.Join(dir, "id_ed25519")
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
	khPath = filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(khPath, []byte(knownhosts.Line([]string{"127.0.0.1:22"}, hostPub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return keyPath, khPath
}

// 老写法 I3_SSH_SIT_* 必须继续生效；I3_SSH_UAT_* 要被认成 UAT；别的名字报错而不是静默忽略。
func TestConfigureSSHSITResolvesTargetsPerEnv(t *testing.T) {
	keyPath, khPath := sshTestKeyFiles(t)
	setEnv := func(t *testing.T, env string) {
		t.Helper()
		t.Setenv("I3_SSH_SIT_HOST", "127.0.0.1:22")
		t.Setenv("I3_SSH_SIT_PUBLIC_URL", "http://127.0.0.1:18082")
		t.Setenv("I3_SSH_SIT_KEY_FILE", keyPath)
		t.Setenv("I3_SSH_SIT_KNOWN_HOSTS_FILE", khPath)
		t.Setenv("I3_SSH_SIT_UNITS", "*")
		t.Setenv("I3_SSH_SIT_GOARCH", "")
		t.Setenv("I3_SSH_SIT_ENV", env)
	}
	t.Run("legacy_sit_unchanged", func(t *testing.T) {
		setEnv(t, "")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT failed: %v", err)
		}
		target := srv.sshTarget("SIT")
		if target == nil || target.env != "SIT" || target.publicURL != "http://127.0.0.1:18082" {
			t.Fatalf("I3_SSH_SIT_* 应继续解析成 SIT 目标：%+v", target)
		}
		if srv.sshTarget("UAT") != nil {
			t.Fatal("没配 UAT 时不该有 UAT 目标")
		}
	})

	t.Run("uat_group_recognized", func(t *testing.T) {
		setEnv(t, "")
		t.Setenv("I3_SSH_UAT_HOST", "127.0.0.1:22")
		t.Setenv("I3_SSH_UAT_PUBLIC_URL", "http://127.0.0.1:18083")
		t.Setenv("I3_SSH_UAT_KEY_FILE", keyPath)
		t.Setenv("I3_SSH_UAT_KNOWN_HOSTS_FILE", khPath)
		t.Setenv("I3_SSH_UAT_UNITS", "*")
		t.Setenv("I3_SSH_UAT_DATA_STORE", "none")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT failed: %v", err)
		}
		uat := srv.sshTarget("UAT")
		if uat == nil || uat.env != "UAT" || uat.publicURL != "http://127.0.0.1:18083" || uat.dataStore() != "none" {
			t.Fatalf("I3_SSH_UAT_* 应解析成 UAT 目标：%+v", uat)
		}
		if sit := srv.sshTarget("SIT"); sit == nil || sit.env != "SIT" {
			t.Fatalf("SIT 那一组应同时生效：%+v", sit)
		}
		// 大小写与别名同样归一：STAGING = 预发。
		t.Setenv("I3_SSH_STAGING_HOST", "127.0.0.1:22")
		t.Setenv("I3_SSH_STAGING_PUBLIC_URL", "http://127.0.0.1:18084")
		t.Setenv("I3_SSH_STAGING_KEY_FILE", keyPath)
		t.Setenv("I3_SSH_STAGING_KNOWN_HOSTS_FILE", khPath)
		srv2 := &Server{}
		if err := srv2.ConfigureSSHSIT(); err != nil {
			t.Fatalf("ConfigureSSHSIT(STAGING) failed: %v", err)
		}
		if got := srv2.sshTarget("预发"); got == nil || got.publicURL != "http://127.0.0.1:18084" {
			t.Fatalf("STAGING 应归一成 预发：%+v", got)
		}
	})

	t.Run("unknown_env_rejected", func(t *testing.T) {
		setEnv(t, "")
		t.Setenv("I3_SSH_QA_HOST", "127.0.0.1:22")
		t.Setenv("I3_SSH_QA_PUBLIC_URL", "http://127.0.0.1:18085")
		t.Setenv("I3_SSH_QA_KEY_FILE", keyPath)
		t.Setenv("I3_SSH_QA_KNOWN_HOSTS_FILE", khPath)
		srv := &Server{}
		err := srv.ConfigureSSHSIT()
		if err == nil {
			t.Fatal("非法环境名必须报错，不能静默忽略")
		}
		if !strings.Contains(err.Error(), "I3_SSH_QA") {
			t.Fatalf("报错要点名那一组环境变量：%v", err)
		}
	})

	t.Run("legacy_env_override_must_be_release_env", func(t *testing.T) {
		setEnv(t, "QA")
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err == nil || !strings.Contains(err.Error(), "I3_SSH_SIT_ENV") {
			t.Fatalf("I3_SSH_SIT_ENV=QA 应报错：%v", err)
		}
	})

	t.Run("duplicate_target_for_env_rejected", func(t *testing.T) {
		// I3_SSH_SIT_ENV=UAT 与 I3_SSH_UAT_* 同时配：同一个环境只能发到一台机器。
		setEnv(t, "UAT")
		t.Setenv("I3_SSH_UAT_HOST", "127.0.0.1:22")
		t.Setenv("I3_SSH_UAT_PUBLIC_URL", "http://127.0.0.1:18083")
		t.Setenv("I3_SSH_UAT_KEY_FILE", keyPath)
		t.Setenv("I3_SSH_UAT_KNOWN_HOSTS_FILE", khPath)
		srv := &Server{}
		if err := srv.ConfigureSSHSIT(); err == nil || !strings.Contains(err.Error(), "两组") {
			t.Fatalf("同一环境配两组应报错：%v", err)
		}
	})
}

// 汇总：一个环境有 active 批次且有健康证据 → ok；账本无事实 → unknown + 原因；
// 进程已死 → dead。健康判断复用 releaseBatchView，不另写一套。
func TestReleaseEnvsSummaryHealth(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目一",
	}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, h.st, "ru1", "pbc", "p1")

	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	srv.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	// 一个真能起起来的小脚本（stub 进程就是「真进程」，与 #19/#41 的写法一致）。
	bin := []byte("#!/usr/bin/env python3\n" +
		"import sys\n" +
		"from http.server import HTTPServer, BaseHTTPRequestHandler\n" +
		"class H(BaseHTTPRequestHandler):\n" +
		"    def do_GET(self):\n" +
		"        self.send_response(200); self.end_headers(); self.wfile.write(b'ok')\n" +
		"    def log_message(self, *a): pass\n" +
		"srv = HTTPServer(('127.0.0.1', 0), H)\n" +
		"print('listen=127.0.0.1:%d' % srv.server_address[1], file=sys.stderr, flush=True)\n" +
		"srv.serve_forever()\n")
	digest, _, err := pipe.Store.Put(bin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "ru1", store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No: "1.0.1", By: "fast", At: "2026-11-27 05:00:00",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "ru1", store.FactBuildSucceeded, "i3-pipeline", map[string]any{
		"commit": "1.0.1", "digest": digest, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "ru1", store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1", "digest": digest,
	}); err != nil {
		t.Fatal(err)
	}

	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)

	// 1) 账本里一个批次都没有：每个环境都得是 unknown，并说明「没有发布批次」。
	first := getJSON(t, h, api, "/api/projects/p1/release-envs")
	envs, _ := first["envs"].([]any)
	if len(envs) != len(ReleaseEnvs) {
		t.Fatalf("每个环境一行：%v", first)
	}
	for _, raw := range envs {
		row, _ := raw.(map[string]any)
		if row["health"] != "unknown" || row["reason"] == "" {
			t.Fatalf("空账本应给 unknown + 原因：%v", row)
		}
	}

	// 2) 发到 SIT（本机进程）：SIT 应 ok，UAT 仍是 unknown。
	resp, out := h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"ru1"},
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("发布 SIT 应 201，实际 %d：%v", resp.StatusCode, out)
	}
	batchID, _ := out["id"].(string)
	second := getJSON(t, h, api, "/api/projects/p1/release-envs")
	rows := map[string]map[string]any{}
	for _, raw := range second["envs"].([]any) {
		row, _ := raw.(map[string]any)
		rows[row["env"].(string)] = row
	}
	sit := rows["SIT"]
	if sit["health"] != "ok" || sit["batchId"] != batchID || sit["target"] != "local" {
		t.Fatalf("SIT 应 ok 且指向这一批：%v", sit)
	}
	unitsOfSit, _ := sit["units"].([]any)
	if len(unitsOfSit) != 1 {
		t.Fatalf("SIT 应列出在跑单元：%v", sit)
	}
	if u := unitsOfSit[0].(map[string]any); u["tag"] != "v1.0.0" || u["digest"] != digest || u["url"] == "" {
		t.Fatalf("在跑单元的 tag / digest / 地址应来自批次锁定的那一份：%v", u)
	}
	if uat := rows["UAT"]; uat["health"] != "unknown" || uat["batchId"] != nil {
		t.Fatalf("UAT 没发过，应 unknown 且无批次：%v", uat)
	}

	// 3) 进程死掉（模拟执行侧进程消失）→ dead。
	pipe.Stop("ru1", "SIT")
	third := getJSON(t, h, api, "/api/projects/p1/release-envs")
	for _, raw := range third["envs"].([]any) {
		row, _ := raw.(map[string]any)
		if row["env"] == "SIT" {
			if row["health"] != "dead" {
				t.Fatalf("进程停了应判 dead，实际 %v（原因：%v）", row["health"], row["reason"])
			}
		}
	}
}

// 晋级：新批次锁定的 tag / digest 与来源批次一致，并记录来源批次；混入别的单元、
// 来源不是 active、越权都要被拒，且账本不留新事实。
func TestAdvanceLocksSourceBatchAndRejectsBadInput(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目一",
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"au1", "au2"} {
		registerUnitInProject(t, h.st, id, "agent", "p1")
		// Agent 单元没有独立进程：晋级只搬锁定的 tag / digest，不起进程也不碰本机执行侧。
		if _, err := h.st.Append(ctx, id, store.FactCommitCreated, "i3-pipeline", domain.Commit{
			No: "1.0.1", By: "fast", At: "2026-11-27 05:00:00",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, id, store.FactBuildSucceeded, "i3-pipeline", map[string]any{
			"commit": "1.0.1", "digest": "sha256:" + id, "binary": false,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, id, store.FactTagCreated, "SA", map[string]any{
			"tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:" + id,
		}); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	srv.Pipe = pipe
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)

	resp, out := h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"au1", "au2"},
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("发布 SIT 应 201，实际 %d：%v", resp.StatusCode, out)
	}
	srcID, _ := out["id"].(string)

	// 越权：没有 ActTag 的会话 403，且账本没有新批次。
	before, err := srv.loadReleases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	forbidden, _ := h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/advance", map[string]any{
		"from": srcID, "to": "UAT",
	}, "")
	if forbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403，实际 %d", forbidden.StatusCode)
	}
	after, err := srv.loadReleases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Batches) != len(before.Batches) {
		t.Fatalf("越权请求不应落任何事实：%d → %d", len(before.Batches), len(after.Batches))
	}

	// 混入来源批次以外的单元：拒绝。
	resp, out = h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/advance", map[string]any{
		"from": srcID, "to": "UAT", "units": []string{"au1", "intruder"},
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !containsAll(out["error"].(string), "不在来源批次") {
		t.Fatalf("混入非来源单元应 400 并点名：%d %v", resp.StatusCode, out)
	}

	// 只允许往上报：来源是 SIT，目标是 SIT 也不允许（同一个环境）。
	resp, out = h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/advance", map[string]any{
		"from": srcID, "to": "SIT",
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("目标等于来源环境应 400：%d %v", resp.StatusCode, out)
	}

	// 正常晋级：去 UAT（本机进程部署 Agent 定义制品，不起进程）。
	resp, out = h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/advance", map[string]any{
		"from": srcID, "to": "UAT", "units": []string{"au1"}, "note": "晋级验收",
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("晋级到 UAT 应 201，实际 %d：%v", resp.StatusCode, out)
	}
	if out["sourceBatch"] != srcID {
		t.Fatalf("新批次应记录来源批次 %s：%v", srcID, out)
	}
	advUnits, _ := out["units"].([]any)
	if len(advUnits) != 1 {
		t.Fatalf("units 是子集时就只搬一个：%v", out)
	}
	if u := advUnits[0].(map[string]any); u["tag"] != "v1.0.0" || u["digest"] != "sha256:au1" {
		t.Fatalf("晋级锁定的 tag / digest 必须与来源批次一致：%v", u)
	}
	if u := advUnits[0].(map[string]any); u["url"] != nil && u["url"] != "" {
		t.Fatalf("Agent 定义制品没有进程，不该带来源环境的地址：%v", u)
	}

	// 来源批次回滚之后不能再晋级。
	srcBatchID, _ := out["id"].(string)
	resp, out = h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/rollback", map[string]any{
		"id": srcID, "note": "撤下来",
	}, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("回滚来源批次应 200，实际 %d：%v", resp.StatusCode, out)
	}
	resp, out = h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/advance", map[string]any{
		"from": srcID, "to": "预发",
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !containsAll(out["error"].(string), "active") {
		t.Fatalf("来源批次不是 active 应 400：%d %v（晋级批次 %s）", resp.StatusCode, out, srcBatchID)
	}
}

// 远端 SSH 按环境分发：SIT 与 UAT 各一台目标，发到哪个环境就用哪一台的 client，
// 回滚也只走同一台。
func TestSSHTargetsDispatchPerEnv(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目一",
	}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, h.st, "pbc-uat", "pbc", "p1")
	srv := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	srv.Pipe = pipe
	jar := []byte("PK\x03\x04uat-jar")
	digest, _, err := pipe.Store.Put(jar)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "pbc-uat", store.FactCommitCreated, "DA", domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.0"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "pbc-uat", store.FactBuildSucceeded, "x-ops", map[string]any{
		"commit": "1.0.1", "digest": digest, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "pbc-uat", store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1", "digest": digest,
	}); err != nil {
		t.Fatal(err)
	}

	active := map[string]string{}
	var deployedEnv []string
	makeTarget := func(env, publicURL string) *sshSITTarget {
		return &sshSITTarget{
			env:       env,
			allUnits:  true,
			publicURL: publicURL,
			client: &fakeSSHSITClient{
				deployFn: func(_ context.Context, req deployer.SSHDeployRequest, _ []byte) (deployer.SSHDeployResult, error) {
					deployedEnv = append(deployedEnv, req.Env)
					active[req.Env] = req.Commit
					return deployer.SSHDeployResult{OK: true, ImageDigest: remoteImageID.FindString("sha256:" + strings.Repeat("a", 64)), URL: publicURL}, nil
				},
				rollbackFn: func(_ context.Context, req deployer.SSHRollbackRequest) (deployer.SSHDeployResult, error) {
					return deployer.SSHDeployResult{OK: true, ImageDigest: remoteImageID.FindString("sha256:" + strings.Repeat("a", 64)), URL: publicURL}, nil
				},
			},
		}
	}
	// 远端健康探测走 httptest：/healthz 回本环境的提交。
	var targets []*httptest.Server
	for _, env := range []string{"SIT", "UAT"} {
		env := env
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" || active[env] == "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": "pbc-uat", "commit": active[env]})
		}))
		targets = append(targets, target)
		t.Cleanup(target.Close)
		tg := makeTarget(env, target.URL)
		tg.probeURL = target.URL
		srv.setSSHTarget(tg)
	}

	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	resp, out := h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "UAT", "mode": "full", "units": []string{"pbc-uat"},
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("发到 UAT 应 201，实际 %d：%v", resp.StatusCode, out)
	}
	if len(deployedEnv) != 1 || deployedEnv[0] != "UAT" {
		t.Fatalf("发到 UAT 只能用 UAT 那台目标：%v", deployedEnv)
	}
	remote, _ := out["remote"].(map[string]any)
	if remote["provider"] != "ssh" {
		t.Fatalf("批次应记远端 SSH：%v", out)
	}
	batchID, _ := out["id"].(string)

	// 汇总接口里 UAT 应 ok、目标 ssh；SIT 没发过仍 unknown。
	sum := getJSON(t, h, api, "/api/projects/p1/release-envs")
	for _, raw := range sum["envs"].([]any) {
		row, _ := raw.(map[string]any)
		switch row["env"] {
		case "UAT":
			if row["health"] != "ok" || row["target"] != "ssh" || row["batchId"] != batchID {
				t.Fatalf("UAT 汇总不对：%v", row)
			}
		case "SIT":
			if row["health"] != "unknown" {
				t.Fatalf("SIT 没发过应 unknown：%v", row)
			}
		}
	}

	// 回滚只走 UAT 那台目标。
	resp, out = h.doOn(t, api, http.MethodPost, "/api/projects/p1/orch/rollback", map[string]any{
		"id": batchID, "note": "撤",
	}, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("回滚应 200，实际 %d：%v", resp.StatusCode, out)
	}
}
