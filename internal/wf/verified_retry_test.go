package wf_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dapr/durabletask-go/api/protos"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// TestDeliveryWorkflowRetriesActVerifiedOnTransientFailure 验证 Delivery 工作流为 ActVerified 挂接了重试策略：
// 即使在测试全绿 + AI 评审通过 + 构建产物成功之后，第 7/7 步 ActVerified 同步默认 GitLab 仓库遭遇
// 前两次瞬时失败（超过单次 SCM 内部重试，例如自建 GitLab 短暂 502/503），workflow 也会自动重试 ActVerified，
// 在第 3 次成功落盘 FactItemVerified + FactRepoCommitted，不会误将工作项打回 blocked（#IL2C9V）。
func TestDeliveryWorkflowRetriesActVerifiedOnTransientFailure(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
	defer cleanup()

	ctx := t.Context()
	// 为单元补齐项目与单元登记，使 ActVerified 触发 autoCommitRepo -> autoSyncDefaultGitLab。
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "projects", store.FactProjectCreated, "PA", map[string]any{
		"id": "p-review", "name": "项目评审",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": in.PBC, "name": "项目评审", "kind": "pbc", "proj": "p-review",
	}); err != nil {
		t.Fatal(err)
	}
	in.Unit = &wf.UnitInfo{ID: in.PBC, Name: "项目评审", Kind: "pbc", Proj: "p-review"}

	// 模拟修复启动上下文（与 US-30 现场一致：无 retry 策略时 ActVerified 单次失败会立刻调 ActBlocked 标为 blocked）。
	in.OrdinaryStart = nil
	in.RepairStart = &wf.RepairStart{
		OpID: "repair-il2c9v-us30",
		By:   "x-fe",
	}

	var treeCalls atomic.Int32
	var commitCalls atomic.Int32
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "gl-default" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2F"+in.PBC:
			_, _ = w.Write([]byte(`{"id":88,"path":"` + in.PBC + `","path_with_namespace":"i3-products/` + in.PBC + `","web_url":"http://gl/i3-products/` + in.PBC + `","default_branch":"main"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2F"+in.PBC+"/repository/tree":
			// 前 2 次调用返回 502（非传输层 EOF，迫使错误冒泡到 workflow 级 ActVerified 重试），第 3 次成功。
			if treeCalls.Add(1) <= 2 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"message":"502 Bad Gateway"}`))
				return
			}
			_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"}]`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects/i3-products%2F"+in.PBC+"/repository/commits":
			commitCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"sha-il2c9v-ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	runner := &callbackSpecKitRunner{
		specOut: wf.SpecKitOutput{Kind: "ai", Model: "mock-m", Text: "## 1. 业务目标\n按部门筛选。\n## 4. 待澄清问题\n无"},
		planOut: wf.SpecKitOutput{Kind: "ai", Model: "mock-m", Text: "## 1. 方案\n按部门筛选实现。"},
		reviewOut: wf.SpecKitOutput{
			Kind:  "ai",
			Model: "mock-m",
			Text:  "## 1. 评审结论\n结论：通过。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"评审通过\"} -->",
		},
	}
	acts := &wf.Activities{D: wf.Deps{
		Log:        log,
		Exec:       deliveryFixtureExecutor(t, pipe),
		SpecKit:    runner,
		RepoClient: gl.Client(),
		DefaultGitLab: &scm.DefaultGitLab{
			BaseURL: gl.URL, Group: "i3-products", Token: "gl-default", Branch: "main", Visibility: "private",
		},
	}}

	done, calls := runDeliveryWorkflowInMemory(t, acts, "wf-il2c9v-retry-1", in)
	if done.GetOrchestrationStatus() != protos.OrchestrationStatus_ORCHESTRATION_STATUS_COMPLETED {
		t.Fatalf("ActVerified 重试后工作流应正常完成：status=%v failure=%v calls=%v",
			done.GetOrchestrationStatus(), done.GetFailureDetails(), calls)
	}

	verifiedCalls := 0
	blockedCalls := 0
	for _, c := range calls {
		if c == wf.ActVerified {
			verifiedCalls++
		}
		if c == wf.ActBlocked {
			blockedCalls++
		}
	}
	if verifiedCalls != 3 {
		t.Fatalf("ActVerified 应通过 workflow retry 策略重试并在第 3 次成功，实际调用次数=%d calls=%v", verifiedCalls, calls)
	}
	if blockedCalls != 0 {
		t.Fatalf("ActVerified 重试成功后绝不能触发 ActBlocked，实际 blockedCalls=%d calls=%v", blockedCalls, calls)
	}
	if commitCalls.Load() != 1 {
		t.Fatalf("仓库提交应只发生 1 次，实际 commitCalls=%d", commitCalls.Load())
	}

	var result map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &result); err != nil {
		t.Fatalf("解析工作流结果失败：%v", err)
	}
	if ok, _ := result["ok"].(bool); !ok {
		t.Fatalf("工作流结果应为 ok=true，实际 %+v", result)
	}
	if verified, _ := result["verified"].(bool); !verified {
		t.Fatalf("工作流结果应为 verified=true，实际 %+v", result)
	}

	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		t.Fatal(err)
	}
	var verifiedFacts, blockedFacts, repoCommittedFacts int
	for _, f := range facts {
		switch f.Type {
		case store.FactItemVerified:
			verifiedFacts++
		case store.FactItemBlocked:
			blockedFacts++
		case store.FactRepoCommitted:
			repoCommittedFacts++
		}
	}
	if verifiedFacts != 1 {
		t.Fatalf("账本应准确落盘 1 条 FactItemVerified，实际 %d 条", verifiedFacts)
	}
	if blockedFacts != 0 {
		t.Fatalf("账本不应落盘 FactItemBlocked，实际 %d 条", blockedFacts)
	}
	if repoCommittedFacts != 1 {
		t.Fatalf("账本应准确落盘 1 条 FactRepoCommitted，实际 %d 条", repoCommittedFacts)
	}

	v, err := store.Project(in.PBC, facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[in.ItemID]
	if it == nil || it.Run != "waiting" {
		t.Fatalf("最终工作项状态应为 waiting（待打 tag），不应被误标 blocked，实际 %+v", it)
	}
}

// TestVerifiedAutoCommitIdempotentAcrossRetryAfterCommit 验证 autoCommitRepo 的 OpID 幂等保护：
// 当 GitLab 同步已成功提交并落盘 FactRepoCommitted 后，即使 ActVerified 被再次重放，
// 也不会向远端 GitLab 产生重复提交。
func TestVerifiedAutoCommitIdempotentAcrossRetryAfterCommit(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")

	var commitCalls atomic.Int32
	var treeAttempts atomic.Int32
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "gl-default" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fsvc-idem":
			_, _ = w.Write([]byte(`{"id":91,"path":"svc-idem","path_with_namespace":"i3-products/svc-idem","web_url":"http://gl/i3-products/svc-idem","default_branch":"main"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(esc, "/repository/tree"):
			// 前 2 次直接断连（模拟自建 GitLab 瞬时 TCP EOF），验证 SCM 层自动退避重试一次到位。
			if treeAttempts.Add(1) <= 2 {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"}]`))
		case r.Method == http.MethodPost && strings.HasSuffix(esc, "/repository/commits"):
			commitCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"sha-idem-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	_ = log.Ensure(ctx, "units")
	_, _ = log.Append(ctx, "projects", store.FactProjectCreated, "PA", map[string]any{"id": "p1", "name": "幂等项目"})
	_, _ = log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{"id": "svc-idem", "name": "幂等服务", "kind": "pbc", "proj": "p1"})
	_, _ = log.Append(ctx, "svc-idem", store.FactItemCreated, "BA", store.Item{ID: "US-30", PBC: "svc-idem"})
	_, _ = log.Append(ctx, "svc-idem", store.FactArtifactDrafted, "x", domain.Version{
		T: domain.Code, V: "1.0.1", Files: map[string]string{"main.go": "package main"},
	})
	_, _ = log.Append(ctx, "svc-idem", store.FactCommitCreated, "x", store.CommitCreated{Commit: domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:x", Msg: "交付代码",
	}})
	_, _ = log.Append(ctx, "svc-idem", store.FactTestRun, "x", map[string]any{"id": "US-30", "commit": "1.0.1", "pass": 28, "total": 28})

	acts := &wf.Activities{D: wf.Deps{
		Log:        log,
		Exec:       stubExec{},
		RepoClient: gl.Client(),
		DefaultGitLab: &scm.DefaultGitLab{
			BaseURL: gl.URL, Group: "i3-products", Token: "gl-default", Branch: "main", Visibility: "private",
		},
	}}
	step := wf.StepInput{
		Input: wf.Input{
			ItemID: "US-30",
			PBC:    "svc-idem",
			Title:  "幂等服务",
			Type:   "feature",
			Mode:   "fast",
			Unit:   &wf.UnitInfo{ID: "svc-idem", Name: "幂等服务", Kind: "pbc", Proj: "p1"},
		},
		Step: 6,
		OpID: "wf-us30/5",
	}

	// 第 1 次调用：遭遇两次 GitLab TCP EOF，经 SCM 退避重试后成功提交并落盘 FactItemVerified。
	out, err := acts.Verified(ctx, step)
	if err != nil || !out.OK {
		t.Fatalf("首次 Verified 应在 SCM EOF 退避重试后成功：out=%+v err=%v", out, err)
	}
	if treeAttempts.Load() != 3 {
		t.Fatalf("应经由 2 次瞬时 EOF 重试在第 3 次读树成功，实际 treeAttempts=%d", treeAttempts.Load())
	}
	if commitCalls.Load() != 1 {
		t.Fatalf("首次 Verified 应仅提交 1 次，实际 commitCalls=%d", commitCalls.Load())
	}

	// 第 2 次重放同一 OpID：应直接命中幂等短路，不再重复请求 GitLab 提交。
	out2, err := acts.Verified(ctx, step)
	if err != nil || !out2.OK {
		t.Fatalf("重放 Verified 应幂等成功：out=%+v err=%v", out2, err)
	}
	if commitCalls.Load() != 1 {
		t.Fatalf("重放 Verified 绝不能产生重复 GitLab 提交，实际 commitCalls=%d", commitCalls.Load())
	}
}
