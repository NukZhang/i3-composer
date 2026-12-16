package bff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 分批放量（Gitee #IL2RJ2）。
//
// 这一组测试钉住四件事：
//   - 分批成功：两批之间真的隔了一次「上一批过完门禁」的等待，不是并发起进程；
//   - 中途失败 + stop：停在已放量比例，账本有每批进度事实，整批回滚仍能收掉已放的进程；
//   - 中途失败 + continue：后批照跑，批次最终 failed 且 Reason 点名失败的那一批；
//   - 远端目标 + gray：明确 400 + 原因，账本里不多一个批次。

// 可执行桩进程：报出监听地址、等到被停为止（与 release41 同一个形状）。
const canaryStubBinary = "#!/usr/bin/env python3\n" +
	"import sys, time\n" +
	"from http.server import HTTPServer, BaseHTTPRequestHandler\n" +
	"class H(BaseHTTPRequestHandler):\n" +
	"    def do_GET(self):\n" +
	"        self.send_response(200); self.end_headers(); self.wfile.write(b'ok')\n" +
	"    def log_message(self, *a): pass\n" +
	"srv = HTTPServer(('127.0.0.1', 0), H)\n" +
	"print('listen=127.0.0.1:%d' % srv.server_address[1], file=sys.stderr, flush=True)\n" +
	"srv.serve_forever()\n"

// seedDeployableUnit 把一个单元做成「打了 tag、有可部署产物」的状态。
// broken 为真时 digest 指向仓库里没有的字节——部署会在起进程之前失败（#52 的那条路径）。
func seedDeployableUnit(t *testing.T, st *store.Store, art *artifacts.Store, id string, broken bool) {
	t.Helper()
	ctx := t.Context()
	registerUnit(t, st, id)
	if _, err := st.Append(ctx, id, store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No: "1.0.1", By: "fast", At: "2026-11-27 05:00:00",
	}); err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("9", 64)
	if !broken {
		d, _, err := art.Put([]byte(canaryStubBinary))
		if err != nil {
			t.Fatal(err)
		}
		digest = d
	}
	if _, err := st.Append(ctx, id, store.FactBuildSucceeded, "i3-pipeline", map[string]any{
		"commit": "1.0.1", "digest": digest, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, id, store.FactTagCreated, "SA", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}
}

// canaryServer 装一台带执行侧的服务：批次真的会起本机进程。
func canaryServer(t *testing.T, h *harness) (*Server, *httptest.Server, *pipeline.Pipeline) {
	t.Helper()
	b := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	b.Pipe = pipe
	s := httptest.NewServer(b.Handler())
	t.Cleanup(s.Close)
	t.Cleanup(pipe.StopAll)
	return b, s, pipe
}

// progressOf 读 releases 账本里某一批的进度事实（带 batchIndex 的那些）。
func progressOf(t *testing.T, st *store.Store, batchID string) []map[string]any {
	t.Helper()
	facts, err := st.Load(t.Context(), releasesLog)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, f := range facts {
		if f.Type != store.FactReleaseProgress {
			continue
		}
		var p map[string]any
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if id, _ := p["id"].(string); id != batchID {
			continue
		}
		out = append(out, p)
	}
	return out
}

// 分批成功：每一批各自起进程，批间等待发生在第一批过完门禁之后、第二批起进程之前。
//
// 顺序不靠 time.Sleep 断言：注入 canarySleep，在它被调用的那一刻读账本与进程表——
// 那时第 0 批的进度事实必须已经落账、进程必须还活着，第 1 批的进度事实必须还没有。
func TestCanaryReleasesBatchesInOrder(t *testing.T) {
	h := newHarness(t)
	art := artifacts.New(t.TempDir())
	for _, id := range []string{"c1", "c2"} {
		seedDeployableUnit(t, h.st, art, id, false)
	}
	b, s, pipe := canaryServer(t, h)
	b.Pipe.Store = art

	var mu sync.Mutex
	var waits []time.Duration
	var observed []map[string]any
	b.canarySleep = func(_ context.Context, d time.Duration) error {
		mu.Lock()
		defer mu.Unlock()
		waits = append(waits, d)
		// 等待发生时读一次现场：这就是「上一批已经过完门禁，下一批还没起」的那一刻。
		view, err := store.ProjectReleases(loadOf(t, h.st, releasesLog))
		if err != nil {
			t.Errorf("读账本：%v", err)
			return nil
		}
		if len(view.Batches) != 1 {
			t.Errorf("等待时应只有一个批次：%+v", view.Batches)
			return nil
		}
		observed = append(observed, map[string]any{
			"batchID": view.Batches[0].ID,
			"units":   view.Batches[0].Units,
		})
		return nil
	}

	resp, out := h.doOn(t, s, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "UAT", "mode": "gray", "units": []string{"c1", "c2"},
		"canary": map[string]any{
			"batches":         []map[string]any{{"units": []string{"c1"}}, {"units": []string{"c2"}}},
			"intervalSeconds": 7,
			"onFailure":       "stop",
		},
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("分批发布应 201，实际 %d：%v", resp.StatusCode, out)
	}
	mu.Lock()
	if len(waits) != 1 || waits[0] != 7*time.Second {
		t.Fatalf("两批之间应正好等一次 7s，实际 %v", waits)
	}
	if len(observed) != 1 {
		t.Fatalf("应在等待时观测到一次现场：%d", len(observed))
	}
	unitsAtWait, _ := observed[0]["units"].([]store.ReleaseUnit)
	mu.Unlock()
	if len(unitsAtWait) != 2 {
		t.Fatalf("批次应锁两个单元：%+v", unitsAtWait)
	}
	// 等待时：c1 已上线、c2 还没有——这就是「分批」而不是「一起上」。
	if unitsAtWait[0].ID != "c1" || unitsAtWait[0].Status != "deployed" || unitsAtWait[0].URL == "" {
		t.Fatalf("等第一批起来之后才该等：%+v", unitsAtWait[0])
	}
	if unitsAtWait[1].ID != "c2" || unitsAtWait[1].Status == "deployed" || unitsAtWait[1].URL != "" {
		t.Fatalf("等待时第二批还没上线：%+v", unitsAtWait[1])
	}

	// 账本：两条进度事实各带自己的 batchIndex；进程都还在。
	prog := progressOf(t, h.st, out["id"].(string))
	if len(prog) != 2 {
		t.Fatalf("应有两条进度事实：%+v", prog)
	}
	for i, p := range prog {
		if idx, ok := p["batchIndex"].(float64); !ok || int(idx) != i {
			t.Fatalf("第 %d 条进度事实的 batchIndex 不对：%+v", i, p)
		}
	}
	if !pipe.Alive("c1", "UAT") || !pipe.Alive("c2", "UAT") {
		t.Fatal("两批的进程都该活着")
	}

	// 批次视图给出放量比例：2/2 = 100%。
	st, _ := out["canaryStatus"].(map[string]any)
	if st == nil || st["known"] != true || st["deployed"].(float64) != 2 || st["percent"].(float64) != 100 {
		t.Fatalf("放量比例应是 2/2：%v", out["canaryStatus"])
	}
}

// 分批中途失败 + stop：停在已放量比例，账本有每批进度事实，整批回滚仍能把已放的进程收掉。
func TestCanaryStopLeavesPartialRolloutRollbackable(t *testing.T) {
	h := newHarness(t)
	art := artifacts.New(t.TempDir())
	seedDeployableUnit(t, h.st, art, "s1", false)
	seedDeployableUnit(t, h.st, art, "s2", true) // 产物不在仓库里：第二批必然失败
	seedDeployableUnit(t, h.st, art, "s3", false)
	b, s, pipe := canaryServer(t, h)
	b.Pipe.Store = art
	b.canarySleep = func(context.Context, time.Duration) error { return nil }

	resp, out := h.doOn(t, s, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "UAT", "mode": "gray", "units": []string{"s1", "s2", "s3"},
		"canary": map[string]any{
			"batches": []map[string]any{
				{"units": []string{"s1"}}, {"units": []string{"s2"}}, {"units": []string{"s3"}},
			},
			"onFailure": "stop",
		},
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("第二批失败应 400，实际 %d：%v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !containsAll(msg, "停在第 2 批", "已放量比例") {
		t.Fatalf("失败原因应说清停在第几批：%s", msg)
	}

	// 停在已放量比例：第一批的进程还在，第三批根本没起。
	if !pipe.Alive("s1", "UAT") {
		t.Fatal("已放量的第一批不该被收回")
	}
	if pipe.Alive("s3", "UAT") {
		t.Fatal("失败之后不该再起第三批")
	}

	rv, err := b.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Batches) != 1 {
		t.Fatalf("应只有一个批次：%+v", rv.Batches)
	}
	batch := rv.Batches[0]
	if batch.Status != "failed" || !strings.Contains(batch.Reason, "第 2 批") {
		t.Fatalf("批次应 failed 且点名第二批：%+v", batch)
	}
	prog := progressOf(t, h.st, batch.ID)
	if len(prog) != 1 || prog[0]["unit"] != "s1" {
		t.Fatalf("失败时账本里应只有第一批的进度事实：%+v", prog)
	}
	st := batch.CanaryStatus()
	if !st.Known || st.Deployed != 1 || st.Total != 3 || st.Percent != 33 {
		t.Fatalf("放量比例应是 1/3：%+v", st)
	}
	if len(st.Batches) != 3 || st.Batches[0].Status != "deployed" || st.Batches[1].Status != "failed" || st.Batches[2].Status != "pending" {
		t.Fatalf("逐批状态不对：%+v", st.Batches)
	}

	// 整批回滚：批次是 failed（不是 active），已放的进程照样要收掉。
	resp, out = h.doOn(t, s, http.MethodPost, "/api/projects/p1/orch/rollback", map[string]any{
		"id": batch.ID, "note": "停在 1/3 后整批撤回",
	}, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("失败批次也应能整批回滚，实际 %d：%v", resp.StatusCode, out)
	}
	if pipe.Alive("s1", "UAT") {
		t.Fatal("回滚后已放量的进程还在")
	}
	after, err := b.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Batches[0].Status != "rolledback" {
		t.Fatalf("回滚后批次应是 rolledback：%+v", after.Batches[0])
	}
}

// 分批中途失败 + continue：后批照跑，批次最终 failed，Reason 点名失败的那一批。
func TestCanaryContinueKeepsGoingAndNamesFailedBatch(t *testing.T) {
	h := newHarness(t)
	art := artifacts.New(t.TempDir())
	seedDeployableUnit(t, h.st, art, "k1", false)
	seedDeployableUnit(t, h.st, art, "k2", true)
	seedDeployableUnit(t, h.st, art, "k3", false)
	b, s, pipe := canaryServer(t, h)
	b.Pipe.Store = art
	b.canarySleep = func(context.Context, time.Duration) error { return nil }

	resp, out := h.doOn(t, s, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "UAT", "mode": "gray", "units": []string{"k1", "k2", "k3"},
		"canary": map[string]any{
			"batches": []map[string]any{
				{"units": []string{"k1"}}, {"units": []string{"k2"}}, {"units": []string{"k3"}},
			},
			"onFailure": "continue",
		},
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("continue 策略下请求本身应成功（批次状态在响应里说明），实际 %d：%v", resp.StatusCode, out)
	}
	if status, _ := out["status"].(string); status != "failed" {
		t.Fatalf("continue 跑完也应是 failed：%v", out["status"])
	}
	reason, _ := out["reason"].(string)
	if !strings.Contains(reason, "第 2 批") || !strings.Contains(reason, "continue") {
		t.Fatalf("Reason 应点名失败的第二批并说明按 continue 跑完：%s", reason)
	}
	// 后批确实继续跑了。
	if !pipe.Alive("k3", "UAT") {
		t.Fatal("continue 策略下第三批应继续上线")
	}
	prog := progressOf(t, h.st, out["id"].(string))
	if len(prog) != 2 {
		t.Fatalf("应有两批的进度事实（第二批失败没有进度）：%+v", prog)
	}
	rv, err := b.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Batches) != 1 || rv.Batches[0].Status != "failed" {
		t.Fatalf("账本里批次应是 failed：%+v", rv.Batches)
	}
	if len(rv.Batches[0].FailedBatches) != 1 || rv.Batches[0].FailedBatches[0] != 1 {
		t.Fatalf("失败批次下标应是 1：%+v", rv.Batches[0].FailedBatches)
	}
	st := rv.Batches[0].CanaryStatus()
	if st.Deployed != 2 || st.Percent != 66 {
		t.Fatalf("已放量应是 2/3：%+v", st)
	}
}

// 远端目标不支持分批：明确 400 + 原因，账本里不多一个批次。
func TestCanaryRejectedOnRemoteTarget(t *testing.T) {
	h := newHarness(t)
	art := artifacts.New(t.TempDir())
	seedDeployableUnit(t, h.st, art, "r1", false)
	seedDeployableUnit(t, h.st, art, "r2", false)
	b, s, _ := canaryServer(t, h)
	b.Pipe.Store = art
	// 只挂 SIT 的远端目标：SIT 上这两个单元会被判定为「走远端」。
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(target.Close)
	b.setSSHTarget(&sshSITTarget{
		env: "SIT", allUnits: true, publicURL: target.URL,
		client: &fakeSSHSITClient{
			deployFn: func(context.Context, deployer.SSHDeployRequest, []byte) (deployer.SSHDeployResult, error) {
				t.Error("不支持分批的目标不该真的发出去")
				return deployer.SSHDeployResult{}, errors.New("不该走到这里")
			},
		},
	})

	resp, out := h.doOn(t, s, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "SIT", "mode": "gray", "units": []string{"r1", "r2"},
		"canary": map[string]any{
			"batches": []map[string]any{{"units": []string{"r1"}}, {"units": []string{"r2"}}},
		},
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("远端目标上的 gray 应 400，实际 %d：%v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !containsAll(msg, "不支持", "mode=full") {
		t.Fatalf("拒绝原因应说清为什么不支持、并指回全量：%s", msg)
	}
	rv, err := b.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Batches) != 0 {
		t.Fatalf("被拒绝的分批不该落批次：%+v", rv.Batches)
	}
}

// 分批参数本身的校验：空批、覆盖不全、占比不递增、只有一批，都在写批次之前拒绝。
func TestParseCanaryRejectsBadPlans(t *testing.T) {
	units := []string{"a", "b", "c"}
	for name, tc := range map[string]struct {
		in   canaryInput
		want string
	}{
		"只有一批":  {canaryInput{Batches: []canaryBatchInput{{Units: []string{"a", "b", "c"}}}}, "至少要两批"},
		"空批":    {canaryInput{Batches: []canaryBatchInput{{Units: []string{"a"}}, {}}}, "既没给单元集合也没给占比"},
		"覆盖不全":  {canaryInput{Batches: []canaryBatchInput{{Units: []string{"a"}}, {Units: []string{"b"}}}}, "还差 c"},
		"重复单元":  {canaryInput{Batches: []canaryBatchInput{{Units: []string{"a"}}, {Units: []string{"a"}}}}, "出现了两次"},
		"不在勾选里": {canaryInput{Batches: []canaryBatchInput{{Units: []string{"a"}}, {Units: []string{"zz"}}}}, "不在这一批勾选里"},
		"占比不递增": {canaryInput{Batches: []canaryBatchInput{{Percent: 50}, {Percent: 40}}}, "累计占比必须递增"},
		"策略不认识": {canaryInput{Batches: []canaryBatchInput{{Percent: 50}, {Percent: 100}}, OnFailure: "retry"}, "失败策略只能是"},
		"间隔太大":  {canaryInput{Batches: []canaryBatchInput{{Percent: 50}, {Percent: 100}}, IntervalSeconds: 3600}, "批间间隔"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := parseCanary(tc.in, units); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应报 %q，实际 %v", tc.want, err)
			}
		})
	}

	// 占比写法：50% + 100% 切成 2 + 1，顺序与勾选一致。
	plan, order, err := parseCanary(canaryInput{
		Batches: []canaryBatchInput{{Percent: 50}, {Percent: 100}}, IntervalSeconds: 3, OnFailure: "continue",
	}, units)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Batches) != 2 || strings.Join(plan.Batches[0].Units, ",") != "a,b" || strings.Join(plan.Batches[1].Units, ",") != "c" {
		t.Fatalf("50%% + 100%% 应切成 a,b | c：%+v", plan.Batches)
	}
	if strings.Join(order, ",") != "a,b,c" {
		t.Fatalf("放量顺序应与勾选一致：%v", order)
	}
	if plan.IntervalSeconds != 3 || plan.OnFailure != store.CanaryContinue {
		t.Fatalf("计划应原样带上间隔与策略：%+v", plan)
	}
}
