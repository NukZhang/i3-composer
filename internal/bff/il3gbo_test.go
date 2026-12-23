package bff

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

// stubHTTPBin 返回一段可在本机运行并监听随机端口、应答 /healthz 200 的测试二进制脚本。
func stubHTTPBin() []byte {
	return []byte("#!/usr/bin/env python3\n" +
		"import sys\n" +
		"from http.server import HTTPServer, BaseHTTPRequestHandler\n" +
		"class H(BaseHTTPRequestHandler):\n" +
		"    def do_GET(self):\n" +
		"        self.send_response(200); self.end_headers(); self.wfile.write(b'ok')\n" +
		"    def log_message(self, *a): pass\n" +
		"srv = HTTPServer(('127.0.0.1', 0), H)\n" +
		"print('listen=127.0.0.1:%d' % srv.server_address[1], file=sys.stderr, flush=True)\n" +
		"srv.serve_forever()\n")
}

// B12：项目压根未绑定仓库时，预发/生产（以及严格模式 SIT/UAT、晋级到预发/生产）必须直接报「未绑定仓库」，
// 属于明确未通过（ok=false, unknown=false），不得绕成「Git 评审判不了」。
func TestB12UnboundRepoPreprodAndProdReportsMissingRepo(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-nobind", "name": "未绑仓库项目",
	}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, h.st, "dev", "pbc", "p-nobind")

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	art := artifacts.New(t.TempDir())
	pipe.Store = art
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	digest, _, err := art.Put(stubHTTPBin())
	if err != nil {
		t.Fatal(err)
	}
	tree := domain.Tree{domain.Code: "1.0.1"}
	treeSHA := domain.TreeSHA(tree)
	appendReleaseReviewFact(t, h.st, "dev", store.FactArtifactDrafted, domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StAccepted, Files: map[string]string{"main.go": "package main\n"},
	})
	appendReleaseReviewFact(t, h.st, "dev", store.FactCommitCreated, domain.Commit{
		No: "1.0.1", Tree: tree, TreeSHA: treeSHA, Digest: digest,
	})
	appendReleaseReviewFact(t, h.st, "dev", store.FactBuildSucceeded, map[string]any{
		"commit": "1.0.1", "digest": digest, "binary": true,
	})
	appendReleaseReviewFact(t, h.st, "dev", store.FactTagCreated, map[string]string{
		"tag": "v1.0.0", "commit": "1.0.1", "treeSha": treeSHA, "digest": digest,
	})
	// 生产发布需先获得单独授权（#IL2RJ6），本用例测试授权之后的未绑定仓库门禁。
	grantProdReleaseForTest(t, h.st, RoleSA, "p-nobind")

	for _, env := range []string{"预发", "生产"} {
		t.Run("release_"+env, func(t *testing.T) {
			resp, body := h.do(t, http.MethodPost, "/api/projects/p-nobind/orch/release", map[string]any{
				"env": env, "mode": "full", "units": []string{"dev"},
			}, RoleSA)
			msg, _ := body["error"].(string)
			gate, _ := body["gate"].(map[string]any)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("未绑仓库发布 %s 应 400，实际 %d：%v", env, resp.StatusCode, body)
			}
			if !strings.Contains(msg, "未绑定仓库") || !strings.Contains(msg, "预发/生产不可用") || !strings.Contains(msg, env) {
				t.Fatalf("未绑仓库发布 %s 应点名未绑定仓库与环境，实际：%q", env, msg)
			}
			if strings.Contains(msg, "判不了") {
				t.Fatalf("未绑仓库是明确前置未满足，不得归入判不了：%q", msg)
			}
			if gate["key"] != "git-review" || gate["ok"] != false || gate["unknown"] == true {
				t.Fatalf("未绑仓库门禁应 ok=false 且 unknown=false，实际：%+v", gate)
			}
			facts, err := h.st.Load(ctx, releasesLog)
			if err != nil || len(facts) != 0 {
				t.Fatalf("拒绝发布后不应落批次事实：%v %v", facts, err)
			}
		})
	}

	// 先发 SIT，再尝试晋级到预发：同样必须直接报「未绑定仓库」且不落新批次。
	sitResp, sitBody := h.do(t, http.MethodPost, "/api/projects/p-nobind/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"dev"},
	}, RoleSA)
	if sitResp.StatusCode != http.StatusCreated {
		t.Fatalf("SIT 默认放行应 201，实际 %d：%v", sitResp.StatusCode, sitBody)
	}
	sitBatchID, _ := sitBody["id"].(string)
	beforeAdv, err := h.st.Load(ctx, releasesLog)
	if err != nil {
		t.Fatal(err)
	}
	advResp, advBody := h.do(t, http.MethodPost, "/api/projects/p-nobind/orch/advance", map[string]any{
		"from": sitBatchID, "to": "预发",
	}, RoleSA)
	advMsg, _ := advBody["error"].(string)
	advGate, _ := advBody["gate"].(map[string]any)
	if advResp.StatusCode != http.StatusBadRequest || !strings.Contains(advMsg, "未绑定仓库") || strings.Contains(advMsg, "判不了") || advGate["unknown"] == true {
		t.Fatalf("未绑仓库晋级预发应明确报未绑定仓库（非判不了）：%d %v", advResp.StatusCode, advBody)
	}
	afterAdv, err := h.st.Load(ctx, releasesLog)
	if err != nil || len(afterAdv) != len(beforeAdv) {
		t.Fatalf("被拒晋级不得新增批次事实：%d -> %d", len(beforeAdv), len(afterAdv))
	}

	// 开启严格测试门禁时，未绑仓库发 SIT 也应明确报未绑定仓库而非判不了。
	h.bff.strictTestReleases = true
	strictResp, strictBody := h.do(t, http.MethodPost, "/api/projects/p-nobind/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"dev"},
	}, RoleSA)
	strictMsg, _ := strictBody["error"].(string)
	strictGate, _ := strictBody["gate"].(map[string]any)
	if strictResp.StatusCode != http.StatusBadRequest || !strings.Contains(strictMsg, "未绑定仓库") || strictGate["unknown"] == true {
		t.Fatalf("严格模式未绑仓库发 SIT 应报未绑定仓库：%d %v", strictResp.StatusCode, strictBody)
	}
}

// B12 文档互引核对：glossary.md、EXECUTION.md 与 whitepaper.md 对「判不了」的两类处置口径一致并互相引用。
func TestB12DocsGlossaryExecutionMutualReference(t *testing.T) {
	root := filepath.Join("..", "..")
	glossaryBytes, err := os.ReadFile(filepath.Join(root, "docs", "glossary.md"))
	if err != nil {
		t.Fatal(err)
	}
	execBytes, err := os.ReadFile(filepath.Join(root, "docs", "EXECUTION.md"))
	if err != nil {
		t.Fatal(err)
	}
	wpBytes, err := os.ReadFile(filepath.Join(root, "docs", "whitepaper.md"))
	if err != nil {
		t.Fatal(err)
	}
	glossary, execution, whitepaper := string(glossaryBytes), string(execBytes), string(wpBytes)

	if !strings.Contains(glossary, "EXECUTION.md#预发生产门禁与判不了口径") ||
		!strings.Contains(glossary, "OK=true, Unknown=true") ||
		!strings.Contains(glossary, "OK=false, Unknown=true") ||
		!strings.Contains(glossary, "未绑定仓库") {
		t.Fatalf("docs/glossary.md 应统一两类判不了口径并引用 EXECUTION.md")
	}
	if !strings.Contains(execution, "### 预发/生产门禁与「判不了」口径") ||
		!strings.Contains(execution, "glossary.md#三需求与执行") ||
		!strings.Contains(execution, "未绑定仓库，预发/生产不可用") ||
		!strings.Contains(execution, "OK=false, Unknown=true") {
		t.Fatalf("docs/EXECUTION.md 应统一两类判不了口径、说明未绑定仓库并引用 glossary.md")
	}
	if !strings.Contains(whitepaper, "glossary.md#三需求与执行") ||
		!strings.Contains(whitepaper, "EXECUTION.md#预发生产门禁与判不了口径") {
		t.Fatalf("docs/whitepaper.md 应同步两类判不了口径并互引 glossary / EXECUTION")
	}
}

// B14：同一环境先后多个 active 批次，账本保持 status=active 不可变，
// 但接口读时通过 currentForEnv / supersededBy 明确区分「当前生效批次」与「历史上线批次」。
func TestB14HistoricalActiveBatchesDistinguishedFromCurrentEnvBatch(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-b14", "name": "多批次项目",
	}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, h.st, "u1", "pbc", "p-b14")

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	art := artifacts.New(t.TempDir())
	pipe.Store = art
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	digest, _, err := art.Put(stubHTTPBin())
	if err != nil {
		t.Fatal(err)
	}
	appendReleaseReviewFact(t, h.st, "u1", store.FactCommitCreated, domain.Commit{No: "1.0.1", Digest: digest})
	appendReleaseReviewFact(t, h.st, "u1", store.FactBuildSucceeded, map[string]any{"commit": "1.0.1", "digest": digest, "binary": true})
	appendReleaseReviewFact(t, h.st, "u1", store.FactTagCreated, map[string]string{"tag": "v1.0.0", "commit": "1.0.1", "digest": digest})

	release := func(env string) string {
		t.Helper()
		resp, body := h.do(t, http.MethodPost, "/api/projects/p-b14/orch/release", map[string]any{
			"env": env, "mode": "full", "units": []string{"u1"},
		}, RoleSA)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("发布 %s 应 201，实际 %d：%v", env, resp.StatusCode, body)
		}
		if body["currentForEnv"] != true {
			t.Fatalf("刚发布成功的 active 批次应 currentForEnv=true：%v", body)
		}
		return body["id"].(string)
	}

	uat1 := release("UAT")
	uat2 := release("UAT")
	sit1 := release("SIT")

	byBatchID := func() map[string]map[string]any {
		t.Helper()
		resp, out := h.do(t, http.MethodGet, "/api/projects/p-b14/orch", nil, RolePA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("读取编排失败：%d %v", resp.StatusCode, out)
		}
		res := map[string]map[string]any{}
		for _, raw := range out["batches"].([]any) {
			m := raw.(map[string]any)
			res[m["id"].(string)] = m
		}
		return res
	}

	got := byBatchID()
	if got[uat2]["status"] != "active" || got[uat2]["currentForEnv"] != true || got[uat2]["supersededBy"] != nil {
		t.Fatalf("UAT 最新批次应 currentForEnv=true 且无 supersededBy：%v", got[uat2])
	}
	if got[uat1]["status"] != "active" || got[uat1]["currentForEnv"] != false || got[uat1]["supersededBy"] != uat2 {
		t.Fatalf("UAT 历史批次应保留 status=active 且 currentForEnv=false、supersededBy=%s：%v", uat2, got[uat1])
	}
	if got[sit1]["status"] != "active" || got[sit1]["currentForEnv"] != true || got[sit1]["supersededBy"] != nil {
		t.Fatalf("SIT 最新批次应独立保持 currentForEnv=true：%v", got[sit1])
	}

	// 回滚 UAT 最新批次 uat2 后：uat2 变 rolledback，更早的 uat1 不得复活成当前生效批次。
	rbResp, rbBody := h.do(t, http.MethodPost, "/api/projects/p-b14/orch/rollback", map[string]any{
		"id": uat2, "note": "撤掉最新 UAT",
	}, RoleSA)
	if rbResp.StatusCode != http.StatusOK {
		t.Fatalf("回滚失败：%d %v", rbResp.StatusCode, rbBody)
	}
	gotAfter := byBatchID()
	if gotAfter[uat2]["status"] != "rolledback" || gotAfter[uat2]["currentForEnv"] != false {
		t.Fatalf("已回滚批次不应为 currentForEnv：%v", gotAfter[uat2])
	}
	if gotAfter[uat1]["status"] != "active" || gotAfter[uat1]["currentForEnv"] != false || gotAfter[uat1]["supersededBy"] != uat2 {
		t.Fatalf("最新批次回滚后，旧历史批次不应误标为 currentForEnv：%v", gotAfter[uat1])
	}
	if gotAfter[sit1]["currentForEnv"] != true {
		t.Fatalf("UAT 回滚不应影响 SIT 当前生效批次：%v", gotAfter[sit1])
	}

	// 边界校验：当环境顶部存在未落地的 pending 批次时，前一个 active 批次仍为当前生效批次。
	sample := []releaseBatchView{
		{ReleaseBatch: store.ReleaseBatch{ID: "REL-3", Env: "SIT", Status: "pending"}},
		{ReleaseBatch: store.ReleaseBatch{ID: "REL-2", Env: "SIT", Status: "active"}},
		{ReleaseBatch: store.ReleaseBatch{ID: "REL-1", Env: "SIT", Status: "active"}},
	}
	markCurrentEnvBatches(sample)
	if sample[0].CurrentForEnv || !sample[1].CurrentForEnv || sample[2].CurrentForEnv || sample[2].SupersededBy != "REL-2" {
		t.Fatalf("pending 批次不应提前撤掉当前生效 active 标记：%+v", sample)
	}
}

// B15：应用重启回收所有子进程后，环境矩阵、编排批次与 /api/state 的 deploys 均通过读时对账
// 明确显示「进程已不在」及原因、不再留在 success，同时事实账本 100% 不可变。
func TestB15RestartReconcilesMissingProcessesWithoutMutatingLedger(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-b15", "name": "重启对账项目",
	}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, h.st, "svc15", "pbc", "p-b15")

	art := artifacts.New(t.TempDir())
	digest, _, err := art.Put(stubHTTPBin())
	if err != nil {
		t.Fatal(err)
	}
	appendReleaseReviewFact(t, h.st, "svc15", store.FactCommitCreated, domain.Commit{No: "1.0.1", Digest: digest})
	appendReleaseReviewFact(t, h.st, "svc15", store.FactBuildSucceeded, map[string]any{"commit": "1.0.1", "digest": digest, "binary": true})
	appendReleaseReviewFact(t, h.st, "svc15", store.FactTagCreated, map[string]string{"tag": "v1.0.0", "commit": "1.0.1", "digest": digest})

	// 第一次运行：正常部署 SIT。
	srv1 := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe1, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe1.Store = art
	srv1.Pipe = pipe1
	api1 := httptest.NewServer(srv1.Handler())
	t.Cleanup(api1.Close)

	relResp, relBody := h.doOn(t, api1, http.MethodPost, "/api/projects/p-b15/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"svc15"},
	}, RoleSA)
	if relResp.StatusCode != http.StatusCreated {
		t.Fatalf("发布 SIT 应 201，实际 %d：%v", relResp.StatusCode, relBody)
	}
	// 重启前：/api/state 应是 success，release-envs 应 ok / running。
	stBefore := getJSON(t, h, api1, "/api/state?pbc=svc15")
	depsBefore := stBefore["deploys"].([]any)
	if len(depsBefore) != 1 || depsBefore[0].(map[string]any)["status"] != "success" {
		t.Fatalf("重启前运行中的部署应为 success：%v", depsBefore)
	}

	// 记录重启前的原始账本事实快照，用于校验重启对账不污染账本。
	unitFactsBefore, err := h.st.Load(ctx, "svc15")
	if err != nil {
		t.Fatal(err)
	}
	relFactsBefore, err := h.st.Load(ctx, releasesLog)
	if err != nil {
		t.Fatal(err)
	}

	// 模拟应用重启：StopAll 收掉全部子进程，用全新空的 Deployer/Server 挂回同一份账本。
	pipe1.StopAll()
	srv2 := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe2, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe2.Store = art
	srv2.Pipe = pipe2
	t.Cleanup(pipe2.StopAll)
	api2 := httptest.NewServer(srv2.Handler())
	t.Cleanup(api2.Close)

	// 1) 环境矩阵明确报 dead + runtimeStatus=missing + 「进程已不在」原因（包含单元级明细）。
	envsAfter := getJSON(t, h, api2, "/api/projects/p-b15/release-envs")
	var sitRow map[string]any
	for _, raw := range envsAfter["envs"].([]any) {
		m := raw.(map[string]any)
		if m["env"] == "SIT" {
			sitRow = m
		}
	}
	reason, _ := sitRow["reason"].(string)
	if sitRow["health"] != "dead" || sitRow["runtimeStatus"] != "missing" || !strings.Contains(reason, "进程已不在") {
		t.Fatalf("重启后环境矩阵应显示 dead / missing 与进程已不在原因：%v", sitRow)
	}
	sitUnits := sitRow["units"].([]any)
	u0 := sitUnits[0].(map[string]any)
	if u0["runtimeStatus"] != "missing" || u0["ledgerStatus"] != "deployed" || !strings.Contains(u0["reason"].(string), "进程已不在") {
		t.Fatalf("重启后环境矩阵单元明细应标明 runtimeStatus=missing 与原因：%v", u0)
	}

	// 2) 编排视图 live=false 且单元带 runtimeReason。
	orchAfter := getJSON(t, h, api2, "/api/projects/p-b15/orch")
	if lives := orchAfter["live"].([]any); len(lives) != 1 || lives[0] != false {
		t.Fatalf("重启后编排 live 应为 false：%v", lives)
	}
	b0 := orchAfter["batches"].([]any)[0].(map[string]any)
	bu0 := b0["units"].([]any)[0].(map[string]any)
	if bu0["runtimeStatus"] != "missing" || !strings.Contains(bu0["runtimeReason"].(string), "进程已不在") {
		t.Fatalf("重启后批次单元应带 runtimeStatus=missing 与进程已不在原因：%v", bu0)
	}

	// 3) /api/state 的 deploys 不再留在 success，对账为 lost 且保留 ledgerStatus=success 与明确原因。
	stAfter := getJSON(t, h, api2, "/api/state?pbc=svc15")
	depsAfter := stAfter["deploys"].([]any)
	d0 := depsAfter[0].(map[string]any)
	if d0["status"] != "lost" || d0["ledgerStatus"] != "success" || !strings.Contains(d0["reason"].(string), "进程已不在") {
		t.Fatalf("重启后 /api/state deploys 不应留在 success：%v", d0)
	}

	// 4) 守住账本不可变：原始事实一条未增、纯投影 store.Project 仍确定性重放原始记录。
	unitFactsAfter, err := h.st.Load(ctx, "svc15")
	if err != nil {
		t.Fatal(err)
	}
	relFactsAfter, err := h.st.Load(ctx, releasesLog)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(unitFactsBefore, unitFactsAfter) || !reflect.DeepEqual(relFactsBefore, relFactsAfter) {
		t.Fatalf("读时对账不得修改或追加账本事实：unit %d->%d, releases %d->%d",
			len(unitFactsBefore), len(unitFactsAfter), len(relFactsBefore), len(relFactsAfter))
	}
	pureView, err := store.Project("svc15", unitFactsAfter)
	if err != nil {
		t.Fatal(err)
	}
	if len(pureView.Deploys) != 1 || pureView.Deploys[0].Status != "success" || pureView.Deploys[0].LedgerStatus != "" {
		t.Fatalf("纯账本重放应保持确定性原样：%+v", pureView.Deploys)
	}

	// 5) 在新服务上重新发布 SIT 后：新部署为 success，旧重启遗留部署仍为 lost 且原因明确指出「被新部署替换」。
	rel2Resp, rel2Body := h.doOn(t, api2, http.MethodPost, "/api/projects/p-b15/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"svc15"},
	}, RoleSA)
	if rel2Resp.StatusCode != http.StatusCreated {
		t.Fatalf("重新发布 SIT 应 201，实际 %d：%v", rel2Resp.StatusCode, rel2Body)
	}
	stRe := getJSON(t, h, api2, "/api/state?pbc=svc15")
	depsRe := stRe["deploys"].([]any)
	if len(depsRe) != 2 {
		t.Fatalf("重新发布后应有 2 条部署记录：%v", depsRe)
	}
	oldDep, newDep := depsRe[0].(map[string]any), depsRe[1].(map[string]any)
	if oldDep["status"] != "lost" || !strings.Contains(oldDep["reason"].(string), "替换") {
		t.Fatalf("旧部署应被对账为 lost 并说明被替换：%v", oldDep)
	}
	if newDep["status"] != "success" || newDep["ledgerStatus"] != nil {
		t.Fatalf("新部署正在运行应为 success：%v", newDep)
	}
}

// 环境差异第 2 条：种子混合批次（PBC + 纯定义 Agent）在 PBC 进程健康时，环境矩阵与 orch.live
// 不得被纯定义 Agent 拉成 unknown / false；而纯 Agent 批次仍如实报 unknown 并写清原因。
func TestEnvDiff2MixedPBCAndAgentSeedHealth(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-seedmix", "name": "种子混合项目",
	}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, h.st, "dun", "pbc", "p-seedmix")
	registerUnitInProject(t, h.st, "qa", "agent", "p-seedmix")

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	art := artifacts.New(t.TempDir())
	pipe.Store = art
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	digest, _, err := art.Put(stubHTTPBin())
	if err != nil {
		t.Fatal(err)
	}
	// PBC（可执行）
	appendReleaseReviewFact(t, h.st, "dun", store.FactCommitCreated, domain.Commit{No: "1.0.1", Digest: digest})
	appendReleaseReviewFact(t, h.st, "dun", store.FactBuildSucceeded, map[string]any{"commit": "1.0.1", "digest": digest, "binary": true})
	appendReleaseReviewFact(t, h.st, "dun", store.FactTagCreated, map[string]string{"tag": "v1.0.0", "commit": "1.0.1", "digest": digest})
	// Agent（纯定义）
	appendReleaseReviewFact(t, h.st, "qa", store.FactCommitCreated, domain.Commit{No: "1.0.1", Digest: "sha256:qa-def"})
	appendReleaseReviewFact(t, h.st, "qa", store.FactBuildSucceeded, map[string]any{"commit": "1.0.1", "digest": "sha256:qa-def", "binary": false})
	appendReleaseReviewFact(t, h.st, "qa", store.FactTagCreated, map[string]string{"tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:qa-def"})

	// 1) 混合发布 qa + dun 到 SIT。
	resp, body := h.do(t, http.MethodPost, "/api/projects/p-seedmix/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"qa", "dun"},
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("混合发布 SIT 应 201，实际 %d：%v", resp.StatusCode, body)
	}
	// 2) 纯 Agent 发布到 UAT。
	resp2, body2 := h.do(t, http.MethodPost, "/api/projects/p-seedmix/orch/release", map[string]any{
		"env": "UAT", "mode": "full", "units": []string{"qa"},
	}, RoleSA)
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("纯 Agent 发布 UAT 应 201，实际 %d：%v", resp2.StatusCode, body2)
	}

	envResp, envOut := h.do(t, http.MethodGet, "/api/projects/p-seedmix/release-envs", nil, RolePA)
	if envResp.StatusCode != http.StatusOK {
		t.Fatalf("读取环境汇总失败：%d %v", envResp.StatusCode, envOut)
	}
	rows := map[string]map[string]any{}
	for _, raw := range envOut["envs"].([]any) {
		m := raw.(map[string]any)
		rows[m["env"].(string)] = m
	}
	sit := rows["SIT"]
	if sit["health"] != "ok" || sit["runtimeStatus"] != "running" ||
		!strings.Contains(sit["reason"].(string), "可执行单元均在线") ||
		!strings.Contains(sit["reason"].(string), "纯定义单元") {
		t.Fatalf("混合批次中 PBC 健康时应判 ok 并注明纯定义单元，实际：%v", sit)
	}
	uat := rows["UAT"]
	if uat["health"] != "unknown" || uat["runtimeStatus"] != "defined" ||
		!strings.Contains(uat["reason"].(string), "纯定义单元") {
		t.Fatalf("纯 Agent 批次应判 unknown + runtimeStatus=defined 并写明原因，实际：%v", uat)
	}

	// 编排 live[]：混合批次（dun 活着）应为 true，纯 Agent 批次仍为 false。
	orchResp, orchOut := h.do(t, http.MethodGet, "/api/projects/p-seedmix/orch", nil, RolePA)
	if orchResp.StatusCode != http.StatusOK {
		t.Fatalf("读取编排失败：%d %v", orchResp.StatusCode, orchOut)
	}
	batches := orchOut["batches"].([]any)
	lives := orchOut["live"].([]any)
	for i, raw := range batches {
		b := raw.(map[string]any)
		switch b["env"] {
		case "SIT":
			if lives[i] != true {
				t.Fatalf("混合批次 PBC 进程在线时 live 应为 true：%v", b)
			}
		case "UAT":
			if lives[i] != false {
				t.Fatalf("纯 Agent 批次无独立进程，live 应为 false：%v", b)
			}
		}
	}

	// 停掉 dun 进程后，混合批次 SIT 立即变 dead。
	pipe.Stop("dun", "SIT")
	_, envAfterStop := h.do(t, http.MethodGet, "/api/projects/p-seedmix/release-envs", nil, RolePA)
	for _, raw := range envAfterStop["envs"].([]any) {
		m := raw.(map[string]any)
		if m["env"] == "SIT" {
			if m["health"] != "dead" || !strings.Contains(m["reason"].(string), "进程已不在") {
				t.Fatalf("混合批次里 PBC 进程停掉后应判 dead：%v", m)
			}
		}
	}
}

// 环境差异第 3 条：AI 草稿接口兼容制品名大小写（PRD / prd / Ad / AT），归一化为小写落账、响应与并发锁。
func TestEnvDiff3AIDraftArtifactCaseInsensitive(t *testing.T) {
	h := newHarness(t)
	llm := &aiDraftLLM{reply: aiDraftPRDReply}
	h.bff.WorkerModel = llm.start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n设备台账查询与维护")

	// 1) POST 使用大写 PRD 应受理，返回规范小写 artifact="prd"，落账在 domain.PRD 下。
	err := aiDraftWait(t, h, func() {
		code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "PRD"),
			map[string]string{"brdVersion": brd}, RoleBA)
		if code != http.StatusAccepted || out["started"] != true || out["artifact"] != "prd" {
			t.Fatalf("大写 PRD 发起生成应 202 且归一成 prd：%d %v", code, out)
		}
	})
	if err != nil {
		t.Fatalf("大写 PRD 生成失败：%v", err)
	}
	ver := aiDraftLatest(t, h, unit, domain.PRD)
	if ver.T != domain.PRD || ver.Source != domain.SourceAIDraft {
		t.Fatalf("落账应归一为 domain.PRD：%+v", ver)
	}

	// 2) GET 使用混合大小写 Prd 应读到同一条进度。
	code, out := brdRawStatus(t, h, http.MethodGet, aiDraftPath(proj, unit, "Prd"), nil, RoleBA)
	st, _ := out["status"].(map[string]any)
	if code != http.StatusOK || out["artifact"] != "prd" || st == nil || st["version"] != ver.V {
		t.Fatalf("混合大小写 GET 进度应命中同一运行记录：%d %v", code, out)
	}

	// 3) 并发锁归一：lowercase prd 正在跑时，大写 PRD 请求应复用同一锁返回 202 + started=false。
	key := aiDraftKey(proj, unit, domain.PRD)
	if _, started := h.bff.tryBeginAIDraft(key, "prd"); !started {
		t.Fatal("抢占应成功")
	}
	defer h.bff.updateAIDraftRun(key, func(st *aiDraftRun) { st.Running = false })
	code, out = brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "PRD"),
		map[string]string{"brdVersion": brd}, RoleBA)
	if code != http.StatusAccepted || out["started"] != false || out["artifact"] != "prd" {
		t.Fatalf("大小写变体应共享同一并发锁：%d %v", code, out)
	}

	// 4) 混合大小写 Ad 与大写 AT 也同样被解析（缺上游时进入上游校验而非制品名 400）。
	code, out = brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "Ad"),
		map[string]string{"brdVersion": brd}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "已确认的 PRD") {
		t.Fatalf("混合大小写 Ad 应通过制品名校验进入 PRD 依赖检查：%d %v", code, out)
	}
	code, out = brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "AT"),
		map[string]string{"brdVersion": brd}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "已确认的 PRD") {
		t.Fatalf("大写 AT 应通过制品名校验进入 PRD 依赖检查：%d %v", code, out)
	}

	// 5) 非法制品名（无论大小写）仍拒绝 400。
	code, out = brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "CODE"),
		map[string]string{"brdVersion": brd}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "AI 生成只支持") {
		t.Fatalf("非法制品名 CODE 应 400：%d %v", code, out)
	}
}
