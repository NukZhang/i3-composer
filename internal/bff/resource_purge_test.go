package bff

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func seedPurgeProject(t *testing.T, h *harness, id, name string, shared bool) {
	t.Helper()
	ctx := t.Context()
	_ = h.st.Ensure(ctx, projectsLog)
	_ = h.st.Ensure(ctx, unitsLog)
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": id, "name": name, "owner": "PA", "shared": shared,
	}); err != nil {
		t.Fatal(err)
	}
}

func seedPurgeUnit(t *testing.T, h *harness, projID, unitID, name string, repo *store.UnitRepoBinding) int {
	t.Helper()
	ctx := t.Context()
	_ = h.st.Ensure(ctx, unitsLog)
	_ = h.st.Ensure(ctx, unitID)
	f, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: name, Kind: "pbc", Proj: projID, Repo: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactPBCCreated, "PA", map[string]any{"name": name, "kind": "pbc"}); err != nil {
		t.Fatal(err)
	}
	return f.Seq
}

func TestResourcePurgeSingleUnitWithBlueprintAndExternalRepoProtection(t *testing.T) {
	h := newHarness(t)
	h.bff.casGCGrace = 0
	h.bff.defaultGitLab = &scm.DefaultGitLab{
		BaseURL: "http://gitlab.local",
		Group:   "i3-products",
		Token:   "secret-tok",
		Branch:  "main",
	}
	artDir := filepath.Join(t.TempDir(), "art")
	workDir := filepath.Join(t.TempDir(), "work")
	artStore := artifacts.New(artDir)
	h.bff.Pipe = &pipeline.Pipeline{Store: artStore, Work: workDir, Log: h.st}

	deadBlob, _, _ := artStore.Put([]byte("unit-a-only-blob"))
	keepBlob, _, _ := artStore.Put([]byte("unit-b-keep-blob"))

	seedPurgeProject(t, h, "p-test", "清理验证项目", false)
	seqA := seedPurgeUnit(t, h, "p-test", "pbc-a", "订单服务", &store.UnitRepoBinding{
		Provider: "gitlab", BaseURL: "http://gitlab.local", Repo: "i3-products/pbc-a",
		WebURL: "http://gitlab.local/i3-products/pbc-a", Branch: "main", Managed: true,
	})
	seedPurgeUnit(t, h, "p-test", "pbc-b", "支付服务", &store.UnitRepoBinding{
		Provider: "github", Repo: "ext-org/payment-ext", Branch: "main", Managed: false, CredentialID: "cred-ext-1",
	})
	_, _ = h.st.Append(t.Context(), "pbc-a", store.FactBuildSucceeded, "SA", map[string]any{"digest": deadBlob})
	_, _ = h.st.Append(t.Context(), "pbc-b", store.FactBuildSucceeded, "SA", map[string]any{"digest": keepBlob})
	if err := os.MkdirAll(filepath.Join(workDir, "pbc-a", "1.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 添加跨 PBC 蓝图边：pbc-b -> pbc-a。
	_, _ = h.st.Append(t.Context(), unitsLog, store.FactBlueprintEdge, "SA", store.BlueprintEdgeSet{
		Proj:  "p-test",
		Edges: []store.BlueprintEdgeFact{{From: "pbc-b", To: "pbc-a", Via: "OrderAPI"}},
	})

	var deletedRepos []string
	h.bff.deleteGitLabProject = func(_ context.Context, _ *scm.DefaultGitLab, fullPath string) (scm.GitLabDeleteResult, error) {
		deletedRepos = append(deletedRepos, fullPath)
		return scm.GitLabDeleteResult{FullPath: fullPath, Deleted: true, PermanentlyRemoved: true, Detail: "两步永久清除成功"}, nil
	}

	// 1) 未签名请求必须 403。
	resp, _ := h.do(t, http.MethodGet, "/api/units/pbc-a/delete-plan", nil, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unsigned delete-plan want 403, got %d", resp.StatusCode)
	}

	// 2) 只读预检应列出托管 GitLab 仓与 pbc-b -> pbc-a 入边依赖。
	resp, body := h.do(t, http.MethodGet, "/api/units/pbc-a/delete-plan", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete-plan want 200, got %d: %v", resp.StatusCode, body)
	}
	if body["blocked"] != false {
		t.Fatalf("expected unblocked plan, got %v", body)
	}
	managed, _ := body["managedRepos"].([]any)
	incoming, _ := body["incomingDeps"].([]any)
	if len(managed) != 1 || len(incoming) != 1 {
		t.Fatalf("expected 1 managed repo and 1 incoming dep, got managed=%v incoming=%v", managed, incoming)
	}

	// 3) 显式传非空错误名称，或有托管仓时未勾选确认删除（即使不传 confirmName）必须 400。
	resp, _ = h.do(t, http.MethodPost, "/api/units/pbc-a/purge", map[string]any{
		"confirmName": "错误名称", "confirmDeleteRepos": true, "createdSeq": seqA,
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong non-empty confirmName want 400, got %d", resp.StatusCode)
	}
	resp, _ = h.do(t, http.MethodPost, "/api/units/pbc-a/purge", map[string]any{
		"confirmDeleteRepos": false, "createdSeq": seqA,
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unchecked confirmDeleteRepos (omitted confirmName) want 400, got %d", resp.StatusCode)
	}
	resp, _ = h.do(t, http.MethodPost, "/api/units/pbc-a/purge", map[string]any{
		"confirmName": "", "confirmDeleteRepos": false, "createdSeq": seqA,
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unchecked confirmDeleteRepos (empty confirmName) want 400, got %d", resp.StatusCode)
	}

	// 4) 正式彻底删除 pbc-a：不传 confirmName，勾选 confirmDeleteRepos=true 即可放行。
	resp, jobBody := h.do(t, http.MethodPost, "/api/units/pbc-a/purge", map[string]any{
		"confirmDeleteRepos": true, "createdSeq": seqA,
	}, RolePA)
	if resp.StatusCode != http.StatusOK || jobBody["status"] != "completed" {
		t.Fatalf("purge pbc-a without confirmName want completed, got %d: %v", resp.StatusCode, jobBody)
	}
	if len(deletedRepos) != 1 || deletedRepos[0] != "i3-products/pbc-a" {
		t.Fatalf("expected i3-products/pbc-a deleted, got %v", deletedRepos)
	}

	// 核验：单元专属账本物理擦除、工作目录清理、CAS 回收 deadBlob 保留 keepBlob、蓝图悬空边自动解除、UnitID 彻底释放。
	if facts, err := h.st.Load(t.Context(), "pbc-a"); err != nil || len(facts) != 0 {
		t.Fatalf("pbc-a ledger must be physically purged, got len=%d err=%v", len(facts), err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "pbc-a")); !os.IsNotExist(err) {
		t.Fatalf("pbc-a work dir must be deleted")
	}
	if artStore.Exists(deadBlob) {
		t.Fatalf("deadBlob should be swept by CAS GC")
	}
	if !artStore.Exists(keepBlob) {
		t.Fatalf("keepBlob belonging to pbc-b must NOT be swept")
	}
	bp, err := h.bff.loadBlueprint(t.Context(), "p-test")
	if err != nil || len(bp.Edges) != 0 {
		t.Fatalf("dangling edge pbc-b -> pbc-a must be stripped, got %+v err=%v", bp.Edges, err)
	}
	uv, _ := h.bff.loadUnits(t.Context())
	if _, inRemoved := uv.Removed["pbc-a"]; inRemoved {
		t.Fatalf("pbc-a must be removed from UnitsView.Removed to free UnitID")
	}

	// 5) 删除绑定外部仓的 pbc-b：空 confirmName 且无托管仓时可直接删除，绝不调用远端删库 API！
	deletedRepos = nil
	resp, jobB := h.do(t, http.MethodPost, "/api/units/pbc-b/purge", map[string]any{
		"confirmName": "", "confirmDeleteRepos": false,
	}, RolePA)
	if resp.StatusCode != http.StatusOK || jobB["status"] != "completed" {
		t.Fatalf("purge pbc-b with empty confirmName want completed, got %d: %v", resp.StatusCode, jobB)
	}
	if len(deletedRepos) != 0 {
		t.Fatalf("external manually-bound repo must NEVER invoke remote delete, got %v", deletedRepos)
	}
}

func TestResourcePurgeBlocksSharedProjectAndActiveRemoteRelease(t *testing.T) {
	h := newHarness(t)
	seedPurgeProject(t, h, "p-shared", "外部共享项目", true)

	resp, body := h.do(t, http.MethodGet, "/api/projects/p-shared/delete-plan", nil, RolePA)
	if resp.StatusCode != http.StatusOK || body["sharedBlocked"] != true || body["blocked"] != true {
		t.Fatalf("shared project delete-plan must be blocked: %d %v", resp.StatusCode, body)
	}
	resp, _ = h.do(t, http.MethodPost, "/api/projects/p-shared/delete", map[string]any{}, RolePA)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("shared project delete must return 403, got %d", resp.StatusCode)
	}

	// 策略 3A：远端活跃发布批次拦截（409），本地 test 预览不拦截。
	seedPurgeProject(t, h, "p-rel", "发布拦截项目", false)
	seedPurgeUnit(t, h, "p-rel", "pbc-prod", "核心计费", nil)
	seedPurgeUnit(t, h, "p-rel", "pbc-local", "本地测试", nil)
	_ = h.st.Ensure(t.Context(), releasesLog)
	_, _ = h.st.Append(t.Context(), releasesLog, store.FactReleaseBatch, "SA", store.ReleaseBatch{
		ID: "rel-sit-1", Proj: "p-rel", Env: "SIT", Status: "active",
		Remote: &store.RemoteRelease{Provider: "ssh", PublicURL: "http://sit.example.com"},
		Units:  []store.ReleaseUnit{{ID: "pbc-prod", Status: "deployed"}},
	})
	_, _ = h.st.Append(t.Context(), releasesLog, store.FactReleaseBatch, "SA", store.ReleaseBatch{
		ID: "rel-test-1", Proj: "p-rel", Env: "test", Status: "active",
		Units: []store.ReleaseUnit{{ID: "pbc-local", Status: "deployed"}},
	})

	resp, planProd := h.do(t, http.MethodGet, "/api/units/pbc-prod/delete-plan", nil, RolePA)
	if resp.StatusCode != http.StatusOK || planProd["blocked"] != true {
		t.Fatalf("active remote release must block pbc-prod: %d %v", resp.StatusCode, planProd)
	}
	resp, _ = h.do(t, http.MethodPost, "/api/units/pbc-prod/purge", map[string]any{}, RolePA)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("active remote release purge must return 409, got %d", resp.StatusCode)
	}

	// 本地 test 预览环境不拦截，且无托管仓时无需 confirmName 甚至空请求体也可直接彻底删除。
	resp, planLocal := h.do(t, http.MethodGet, "/api/units/pbc-local/delete-plan", nil, RolePA)
	if resp.StatusCode != http.StatusOK || planLocal["blocked"] != false {
		t.Fatalf("local test release must NOT block pbc-local: %d %v", resp.StatusCode, planLocal)
	}
	resp, localJob := h.do(t, http.MethodPost, "/api/units/pbc-local/purge", nil, RolePA)
	if resp.StatusCode != http.StatusOK || localJob["status"] != "completed" {
		t.Fatalf("purge pbc-local with empty body want completed, got %d %v", resp.StatusCode, localJob)
	}
}

func TestResourcePurgePartialFailureWriteFenceAndIdempotentRetry(t *testing.T) {
	h := newHarness(t)
	h.bff.casGCGrace = 0
	h.bff.defaultGitLab = &scm.DefaultGitLab{
		BaseURL: "http://gitlab.local",
		Group:   "i3-products",
		Token:   "secret-tok",
		Branch:  "main",
	}

	seedPurgeProject(t, h, "p-keep", "存量保留项目", false)
	seedPurgeUnit(t, h, "p-keep", "u-keep", "保留单元", nil)
	seedPurgeProject(t, h, "p-retry", "重试验证项目", false)
	seedPurgeUnit(t, h, "p-retry", "u-r1", "单元一", &store.UnitRepoBinding{
		Provider: "gitlab", Repo: "i3-products/u-r1", Managed: true,
	})
	seedPurgeUnit(t, h, "p-retry", "u-r2", "单元二", &store.UnitRepoBinding{
		Provider: "gitlab", Repo: "i3-products/u-r2", Managed: true,
	})

	// 签发 1 个仅归属 p-retry 的单项目 MCP 令牌与 1 个跨项目全量 MCP 令牌，核验仅吊销前者！
	_ = h.st.Ensure(t.Context(), integrationsLog)
	_, _ = h.st.Append(t.Context(), integrationsLog, store.FactMCPTokenIssued, "SA", store.MCPToken{
		ID: "tok-proj", Scope: store.MCPTokenScopeProject, Proj: "p-retry", Label: "单项目令牌", Mask: "i3m_***1",
	})
	_, _ = h.st.Append(t.Context(), integrationsLog, store.FactMCPTokenIssued, "SA", store.MCPToken{
		ID: "tok-all", Scope: store.MCPTokenScopeAll, Label: "全局跨项目令牌", Mask: "i3m_***2",
	})

	// 关联 1 个绑定到 p-retry 的 Super Agent 会话，核验会话被物理清除且索引可读不报错。
	_ = h.st.Ensure(t.Context(), store.SessionPilotIndex)
	sid := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	_, _ = h.st.Append(t.Context(), store.SessionPilotIndex, store.FactSessionIndexed, "superagent", store.SessionIndexed{SessionID: sid})
	_ = h.st.Ensure(t.Context(), store.SessionLedger(sid))
	_, _ = h.st.Append(t.Context(), store.SessionLedger(sid), store.FactSessionCreated, "BA", store.SessionCreated{
		ID: sid, AgentID: domain.SuperAgentID,
		DraftVersion: "sha256:" + strings.Repeat("1", 64),
		OwnerDigest:  "sha256:" + strings.Repeat("2", 64),
	})
	_, _ = h.st.Append(t.Context(), store.SessionLedger(sid), store.FactSessionBound, "BA", domain.CoordinatorSessionBinding("p-retry", sid))

	// 模拟第 1 次执行时 u-r2 远端 GitLab 删除超时失败。
	var (
		mu          sync.Mutex
		callsByRepo = map[string]int{}
		failR2      = true
	)
	h.bff.deleteGitLabProject = func(_ context.Context, _ *scm.DefaultGitLab, fullPath string) (scm.GitLabDeleteResult, error) {
		mu.Lock()
		defer mu.Unlock()
		callsByRepo[fullPath]++
		if fullPath == "i3-products/u-r2" && failR2 {
			return scm.GitLabDeleteResult{FullPath: fullPath}, errors.New("gitlab 504 timeout")
		}
		return scm.GitLabDeleteResult{FullPath: fullPath, Deleted: true, PermanentlyRemoved: true, Detail: "已永久删除"}, nil
	}

	// 校验前置门禁：显式传入错误非空 confirmName 或有托管仓未勾选 confirmDeleteRepos 均必须 400。
	if resp, _ := h.do(t, http.MethodPost, "/api/projects/p-retry/delete", map[string]any{
		"confirmName": "错误项目名", "confirmDeleteRepos": true,
	}, RolePA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong non-empty project confirmName want 400, got %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/projects/p-retry/delete", map[string]any{
		"confirmDeleteRepos": false,
	}, RolePA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("project with managed repos without confirmDeleteRepos want 400, got %d", resp.StatusCode)
	}

	// 第 1 次删除（不传 confirmName）：进入 failed，本地账本保留，写栅栏生效！
	resp, job1 := h.do(t, http.MethodPost, "/api/projects/p-retry/delete", map[string]any{
		"confirmDeleteRepos": true,
	}, RolePA)
	if resp.StatusCode != http.StatusOK || job1["status"] != "failed" {
		t.Fatalf("first attempt want status=failed, got %d: %v", resp.StatusCode, job1)
	}
	// 列表透出 deleting=true && deleteFailed=true。
	_, plist := h.do(t, http.MethodGet, "/api/projects", nil, RolePA)
	foundFailedBadge := false
	for _, raw := range plist["projects"].([]any) {
		p := raw.(map[string]any)
		if p["id"] == "p-retry" && p["deleting"] == true && p["deleteFailed"] == true {
			foundFailedBadge = true
		}
	}
	if !foundFailedBadge {
		t.Fatalf("expected p-retry to show deleting=true && deleteFailed=true in /api/projects: %v", plist["projects"])
	}
	// 写栅栏必须拦截新写入（409 Conflict）。
	respFence, _ := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "u-new", "name": "栅栏拦截测试", "kind": "pbc", "proj": "p-retry",
	}, RolePA)
	if respFence.StatusCode != http.StatusConflict {
		t.Fatalf("write fence must block creating unit under deleting project with 409, got %d", respFence.StatusCode)
	}

	// 第 2 次一键重试（Deleting == true）：错误非空 confirmName 仍拒绝；不传 confirmName 可直接续跑，
	// 仅重跑失败的 u-r2，已完成的 u-r1 不重复调用！
	mu.Lock()
	failR2 = false
	mu.Unlock()
	if resp, _ := h.do(t, http.MethodPost, "/api/projects/p-retry/delete", map[string]any{
		"confirmName": "不匹配名称", "confirmDeleteRepos": true,
	}, RolePA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("retry with wrong non-empty confirmName want 400, got %d", resp.StatusCode)
	}
	resp, job2 := h.do(t, http.MethodPost, "/api/projects/p-retry/delete", map[string]any{
		"confirmDeleteRepos": true,
	}, RolePA)
	if resp.StatusCode != http.StatusOK || job2["status"] != "completed" {
		t.Fatalf("retry attempt without confirmName want status=completed, got %d: %v", resp.StatusCode, job2)
	}
	if callsByRepo["i3-products/u-r1"] != 1 || callsByRepo["i3-products/u-r2"] != 2 {
		t.Fatalf("u-r1 must not be re-called on retry; calls=%v", callsByRepo)
	}

	// 验证 p-retry 已从默认列表与 ?archived=1 均彻底消失，p-keep 完好无损。
	_, plistAfter := h.do(t, http.MethodGet, "/api/projects?archived=1", nil, RolePA)
	projs := plistAfter["projects"].([]any)
	if len(projs) != 1 || projs[0].(map[string]any)["id"] != "p-keep" {
		t.Fatalf("only p-keep should remain even with ?archived=1, got %v", projs)
	}

	// 验证单项目 MCP 令牌已吊销，跨项目令牌保持活跃！
	mcpView, err := h.bff.loadMCPTokens(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range mcpView.List {
		if tok.ID == "tok-proj" && !tok.Revoked {
			t.Fatalf("project-scoped MCP token tok-proj should be revoked")
		}
		if tok.ID == "tok-all" && tok.Revoked {
			t.Fatalf("cross-project MCP token tok-all must NOT be revoked")
		}
	}

	// 验证关联会话账本已物理擦除，且试点索引仍健康可解析返回空列表。
	if sessFacts, err := h.st.Load(t.Context(), store.SessionLedger(sid)); err != nil || len(sessFacts) != 0 {
		t.Fatalf("session ledger should be purged, got len=%d err=%v", len(sessFacts), err)
	}
	idxFacts, err := h.st.Load(t.Context(), store.SessionPilotIndex)
	if err != nil {
		t.Fatal(err)
	}
	aliveSessions, err := indexedAgentSessionIDs(idxFacts)
	if err != nil || len(aliveSessions) != 0 {
		t.Fatalf("indexedAgentSessionIDs after purge should succeed with 0 alive, got %v err=%v", aliveSessions, err)
	}
}

func TestResourcePurgeForceSkipFailedExternalCompletesLocalCleanup(t *testing.T) {
	h := newHarness(t)
	h.bff.defaultGitLab = &scm.DefaultGitLab{BaseURL: "http://gitlab.local", Group: "i3-products", Token: "tok"}
	seedPurgeProject(t, h, "p-skip", "强制跳过测试", false)
	seedPurgeUnit(t, h, "p-skip", "u-skip", "跳过单元", &store.UnitRepoBinding{
		Provider: "gitlab", Repo: "i3-products/u-skip", Managed: true,
	})
	h.bff.deleteGitLabProject = func(_ context.Context, _ *scm.DefaultGitLab, fullPath string) (scm.GitLabDeleteResult, error) {
		return scm.GitLabDeleteResult{FullPath: fullPath}, errors.New("403 forbidden")
	}

	// 首次失败（无需 confirmName）
	resp, job1 := h.do(t, http.MethodPost, "/api/units/u-skip/purge", map[string]any{
		"confirmDeleteRepos": true,
	}, RolePA)
	if resp.StatusCode != http.StatusOK || job1["status"] != "failed" {
		t.Fatalf("want failed, got %d %v", resp.StatusCode, job1)
	}

	// 显式勾选 forceSkipFailedExternal=true 后完成本地清理（Deleting 态重试同样无需 confirmName）。
	resp, job2 := h.do(t, http.MethodPost, "/api/units/u-skip/purge", map[string]any{
		"confirmDeleteRepos": true, "forceSkipFailedExternal": true,
	}, RolePA)
	if resp.StatusCode != http.StatusOK || job2["status"] != "completed" {
		t.Fatalf("forceSkipFailedExternal want completed, got %d %v", resp.StatusCode, job2)
	}
	if facts, _ := h.st.Load(t.Context(), "u-skip"); len(facts) != 0 {
		t.Fatalf("u-skip local ledger should be purged after forceSkip")
	}
}

func TestResourcePurgePrivateWorkspaceEnforcesMemberAndViewerBoundaries(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	_ = h.st.Ensure(ctx, projectsLog)
	_ = h.st.Ensure(ctx, unitsLog)
	_, _ = h.st.Append(ctx, projectsLog, store.FactWorkspaceCreated, "PA", map[string]any{
		"id": "ws-priv", "name": "私有团队空间", "private": true,
	})
	_, _ = h.st.Append(ctx, projectsLog, store.FactWorkspaceMemberAdded, "PA", store.WorkspaceMemberPayload{
		Ws: "ws-priv", Kind: store.MemberKindHuman, ID: "PA", Name: "PA", Access: store.WorkspaceAccessAdmin,
	})
	_, _ = h.st.Append(ctx, projectsLog, store.FactWorkspaceMemberAdded, "PA", store.WorkspaceMemberPayload{
		Ws: "ws-priv", Kind: store.MemberKindHuman, ID: "DA", Name: "DA", Access: store.WorkspaceAccessViewer,
	})
	_, _ = h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-priv", "ws": "ws-priv", "name": "机密项目", "owner": "PA", "private": true,
	})
	seedPurgeUnit(t, h, "p-priv", "u-priv", "机密单元", nil)

	// 1) 非成员 BA 访问 delete-plan 与 delete 均返回 403。
	if resp, _ := h.do(t, http.MethodGet, "/api/projects/p-priv/delete-plan", nil, RoleBA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member delete-plan want 403, got %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/units/u-priv/purge", map[string]any{}, RoleBA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member unit purge want 403, got %d", resp.StatusCode)
	}

	// 2) 只读 viewer DA 同样返回 403（零副作用）。
	if resp, _ := h.do(t, http.MethodGet, "/api/units/u-priv/delete-plan", nil, RoleDA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer unit delete-plan want 403, got %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/projects/p-priv/delete", map[string]any{}, RoleDA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer project delete want 403, got %d", resp.StatusCode)
	}

	// 3) 空间管理员 PA 可正常读取预检并删除（显式传匹配的 confirmName 向后兼容放行）。
	if resp, _ := h.do(t, http.MethodGet, "/api/projects/p-priv/delete-plan", nil, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("admin delete-plan want 200, got %d", resp.StatusCode)
	}
	if resp, body := h.do(t, http.MethodPost, "/api/projects/p-priv/delete", map[string]any{"confirmName": "机密项目"}, RolePA); resp.StatusCode != http.StatusOK || body["status"] != "completed" {
		t.Fatalf("admin project delete with matching confirmName want completed, got %d %v", resp.StatusCode, body)
	}

	// 4) 无托管仓项目在不传 confirmName（甚至空 JSON / 空请求体）时直接放行删除。
	seedPurgeProject(t, h, "p-empty-1", "无托管仓项目一", false)
	if resp, body := h.do(t, http.MethodPost, "/api/projects/p-empty-1/delete", map[string]any{}, RolePA); resp.StatusCode != http.StatusOK || body["status"] != "completed" {
		t.Fatalf("delete project with empty json body want completed, got %d %v", resp.StatusCode, body)
	}
	seedPurgeProject(t, h, "p-empty-2", "无托管仓项目二", false)
	if resp, body := h.do(t, http.MethodPost, "/api/projects/p-empty-2/delete", nil, RolePA); resp.StatusCode != http.StatusOK || body["status"] != "completed" {
		t.Fatalf("delete project with nil body want completed, got %d %v", resp.StatusCode, body)
	}
}
