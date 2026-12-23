package bff

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

// grantProdReleaseForTest 为已有单测预置「生产发布单独授权」前置事实（Gitee #IL2RJ6）。
func grantProdReleaseForTest(t *testing.T, st *store.Store, role Role, proj string) {
	t.Helper()
	if err := appendProdReleaseGrantFact(t.Context(), st, string(RoleSA), "role", string(role), roleNames[role], string(role), proj, "测试夹具授权"); err != nil {
		t.Fatalf("预置生产发布授权失败：%v", err)
	}
}

func setupOpsProjectAndAgentUnit(t *testing.T, h *harness, proj, projName, unitID, unitName string, withTag bool) {
	t.Helper()
	ctx := t.Context()
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": proj, "name": projName,
	}); err != nil {
		t.Fatal(err)
	}
	if unitID == "" {
		return
	}
	registerUnitInProject(t, h.st, unitID, "agent", proj)
	if unitName != "" && unitName != unitID {
		// 覆盖成更易读的单元名称。
		if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
			"id": unitID, "name": unitName, "kind": "agent", "proj": proj,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.st.Append(ctx, unitID, store.FactCommitCreated, "i3-pipeline", domain.Commit{
		No: "1.0.1", By: "fast", At: "2026-12-23 10:00:00",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactBuildSucceeded, "i3-pipeline", map[string]any{
		"commit": "1.0.1", "digest": "sha256:" + unitID, "binary": false,
	}); err != nil {
		t.Fatal(err)
	}
	if withTag {
		if _, err := h.st.Append(ctx, unitID, store.FactTagCreated, "SA", map[string]any{
			"tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:" + unitID,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOpsPermissionMatrixFullLifecycle 完备覆盖权限矩阵：
//   - 默认 4 角色动作表与访客动作表；
//   - SA 更新角色动作集合落进 ops 账本并立即生效于业务接口、/api/role 与 /api/inbox；
//   - 非 SA / 未签名写请求 403 且账本不留事实；
//   - 拒绝把高风险 prodRelease 塞进角色常规矩阵、拒绝移除 SA 的 config/view、CAS 冲突 409。
func TestOpsPermissionMatrixFullLifecycle(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	setupOpsProjectAndAgentUnit(t, h, "p-perm", "权限测试项目", "u-perm", "计费核心", true)

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	// 1. 初始读取权限矩阵：四角色都有默认动作，且无一拥有生产发布单独授权。
	resp, perm := h.do(t, http.MethodGet, "/api/ops/permissions?proj=p-perm", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取权限矩阵应 200，实际 %d：%v", resp.StatusCode, perm)
	}
	if perm["canManagePermissions"] != true {
		t.Fatalf("SA 应可管理权限：%v", perm)
	}
	roles, _ := perm["roles"].([]any)
	if len(roles) != 4 {
		t.Fatalf("应返回 4 个角色，实际 %d", len(roles))
	}
	for _, raw := range roles {
		r := raw.(map[string]any)
		if r["prodReleaseAllowed"] != false {
			t.Fatalf("默认任何角色都不应拥有生产发布授权：%v", r)
		}
		acts := toStringSlice(r["acts"])
		if slices.Contains(acts, string(ActProdRelease)) {
			t.Fatalf("常规角色动作表不得包含高风险 prodRelease：%v", acts)
		}
		if !slices.Contains(acts, string(ActTag)) || !slices.Contains(acts, string(ActView)) {
			t.Fatalf("默认工作台动作缺失：%v", acts)
		}
	}

	// 2. 越权写：BA / PA / DA / 未签名调用修改矩阵都应 403 且 ops 账本零事实。
	for _, role := range []Role{RoleBA, RolePA, RoleDA, ""} {
		r, body := h.do(t, http.MethodPut, "/api/ops/permissions/roles/BA", map[string]any{
			"acts": []string{"view"}, "reason": "越权尝试",
		}, role)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("角色 %q 修改权限矩阵应 403，实际 %d：%v", role, r.StatusCode, body)
		}
	}
	opsFacts, err := h.st.Load(ctx, store.OpsLog)
	if err != nil || len(opsFacts) != 0 {
		t.Fatalf("越权修改矩阵不得落任何账本事实：facts=%d err=%v", len(opsFacts), err)
	}

	// 3. 参数校验：拒绝把高风险 prodRelease 塞入矩阵、拒绝移除 SA 的 config/view、拒绝未知动作与未知角色。
	badCases := []struct {
		name string
		role string
		acts []string
		want string
	}{
		{"prodRelease_in_matrix", "DA", []string{"view", "prodRelease"}, "高风险动作"},
		{"sa_drop_config", "SA", []string{"view", "tag"}, "不能移除 SA"},
		{"sa_drop_view", "SA", []string{"config", "tag"}, "不能移除 SA"},
		{"unknown_act", "BA", []string{"view", "rootAll"}, "未知权限动作"},
		{"unknown_role", "ADMIN", []string{"view"}, "未知角色"},
	}
	for _, tc := range badCases {
		r, body := h.do(t, http.MethodPut, "/api/ops/permissions/roles/"+tc.role, map[string]any{
			"acts": tc.acts,
		}, RoleSA)
		if r.StatusCode != http.StatusBadRequest || !strings.Contains(body["error"].(string), tc.want) {
			t.Fatalf("%s 应 400 且包含 %q，实际 %d：%v", tc.name, tc.want, r.StatusCode, body)
		}
	}
	opsFacts, _ = h.st.Load(ctx, store.OpsLog)
	if len(opsFacts) != 0 {
		t.Fatalf("非法参数修改矩阵不得落账本事实：%d", len(opsFacts))
	}

	// 4. SA 合法收缩 BA 权限：仅保留 view 与 brd（移除 tag、config 等）。
	resp, out := h.do(t, http.MethodPut, "/api/ops/permissions/roles/BA", map[string]any{
		"acts": []string{"view", "brd"}, "reason": "业务角色仅保留查看与 BRD 编辑",
	}, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SA 更新 BA 权限应 200，实际 %d：%v", resp.StatusCode, out)
	}
	if !slices.Contains(toStringSlice(out["removed"]), string(ActTag)) {
		t.Fatalf("变更明细应包含移除 tag：%v", out["removed"])
	}

	// 5. 立即生效验证：
	//    - /api/role 切换为 BA 返回更新后的 acts；
	//    - /api/inbox 返回更新后的 acts；
	//    - BA 调用非生产发布（需要 ActTag）被 403 拒绝且 releases 零事实；
	//    - BA 调用平台员工配置（需要 ActConfig）被 403 拒绝。
	rRole, roleBody := h.do(t, http.MethodPost, "/api/role", map[string]string{"role": "BA"}, RoleSA)
	if rRole.StatusCode != http.StatusOK {
		t.Fatalf("切换角色失败：%d %v", rRole.StatusCode, roleBody)
	}
	roleActs := toStringSlice(roleBody["acts"])
	if slices.Contains(roleActs, string(ActTag)) || !slices.Contains(roleActs, string(ActBrd)) {
		t.Fatalf("/api/role 应立即返回账本裁剪后的 BA 动作：%v", roleActs)
	}
	rInbox, inboxBody := h.do(t, http.MethodGet, "/api/inbox", nil, RoleBA)
	if rInbox.StatusCode != http.StatusOK || slices.Contains(toStringSlice(inboxBody["acts"]), string(ActTag)) {
		t.Fatalf("/api/inbox 应返回裁剪后的 BA 动作：%d %v", rInbox.StatusCode, inboxBody["acts"])
	}
	rRel, _ := h.do(t, http.MethodPost, "/api/projects/p-perm/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"u-perm"},
	}, RoleBA)
	if rRel.StatusCode != http.StatusForbidden {
		t.Fatalf("移除 ActTag 后 BA 发起 SIT 发布应 403，实际 %d", rRel.StatusCode)
	}
	relFacts, _ := h.st.Load(ctx, releasesLog)
	if len(relFacts) != 0 {
		t.Fatalf("越权发布不得写入 releases 账本：%d", len(relFacts))
	}
	rCfg, _ := h.do(t, http.MethodPatch, "/api/workers/x-reviewer/config", map[string]any{
		"concurrency": 2,
	}, RoleBA)
	if rCfg.StatusCode != http.StatusForbidden {
		t.Fatalf("移除 ActConfig 后 BA 修改员工配置应 403，实际 %d", rCfg.StatusCode)
	}

	// 6. CAS 冲突校验：拿着过期的 expectedSeq 修改应 409。
	rCAS, _ := h.do(t, http.MethodPut, "/api/ops/permissions/roles/BA", map[string]any{
		"acts": []string{"view", "brd", "tag"}, "expectedSeq": 999,
	}, RoleSA)
	if rCAS.StatusCode != http.StatusConflict {
		t.Fatalf("过期 expectedSeq 应 409，实际 %d", rCAS.StatusCode)
	}

	// 7. 恢复 BA 的 tag 权限后，BA 可以正常发 SIT，且两条变更都留在审计历史中。
	resp, _ = h.do(t, http.MethodPut, "/api/ops/permissions/roles/BA", map[string]any{
		"acts": []string{"view", "brd", "tag"}, "expectedSeq": 1, "reason": "恢复非生产打标权限",
	}, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("恢复 BA 权限应 200，实际 %d", resp.StatusCode)
	}
	rRelOK, _ := h.do(t, http.MethodPost, "/api/projects/p-perm/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"u-perm"},
	}, RoleBA)
	if rRelOK.StatusCode != http.StatusCreated {
		t.Fatalf("恢复 ActTag 后 BA 发 SIT 应 201，实际 %d", rRelOK.StatusCode)
	}

	_, permAfter := h.do(t, http.MethodGet, "/api/ops/permissions?proj=p-perm", nil, RoleBA)
	if permAfter["canManagePermissions"] != false || permAfter["manageBlockedReason"] == "" {
		t.Fatalf("BA 读取权限视图时应明确标记不可管理及原因：%v", permAfter)
	}
	history, _ := permAfter["history"].([]any)
	if len(history) != 2 {
		t.Fatalf("应有 2 条权限变更历史，实际 %d", len(history))
	}
	latest := history[0].(map[string]any)
	if latest["actor"] != "SA" || latest["reason"] != "恢复非生产打标权限" || !strings.Contains(latest["summary"].(string), "tag") {
		t.Fatalf("最新历史记录字段不完整：%v", latest)
	}
}

// TestOpsProdReleaseSeparateAuthGate 验证高风险「生产发布」单独授权全链路：
//   - 未授权时，无论 release 还是 advance 到「生产」，全部角色（含 SA）一律 403 且零账本事实；
//   - 按项目授予后，仅目标角色/项目放行，跨项目与其他角色仍 403；
//   - 撤销后再次 403；
//   - 成员级授权与移除成员后自动失效。
func TestOpsProdReleaseSeparateAuthGate(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	setupOpsProjectAndAgentUnit(t, h, "p-prod-1", "核心账务", "ag-1", "智能核销", true)
	setupOpsProjectAndAgentUnit(t, h, "p-prod-2", "外围报表", "ag-2", "报表助手", true)

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	// 1. 非生产（SIT）默认不需要生产发布单独授权，先发一个 SIT 批次供后面测 advance 到生产。
	rSIT, sitBody := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"ag-1"},
	}, RoleDA)
	if rSIT.StatusCode != http.StatusCreated {
		t.Fatalf("SIT 发布应 201，实际 %d：%v", rSIT.StatusCode, sitBody)
	}
	sitBatchID := sitBody["id"].(string)

	// 2. 未授权前：所有角色（含 SA、DA）与未签名调用 release/advance 到「生产」必须 403 且零账本事实写入。
	relBefore, _ := h.st.Load(ctx, releasesLog)
	opsBefore, _ := h.st.Load(ctx, store.OpsLog)
	unitBefore, _ := h.st.Load(ctx, "ag-1")

	for _, role := range []Role{RoleBA, RolePA, RoleDA, RoleSA, ""} {
		r1, b1 := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
			"env": "生产", "mode": "full", "units": []string{"ag-1"},
		}, role)
		if r1.StatusCode != http.StatusForbidden {
			t.Fatalf("未授权角色 %q 发生产应 403，实际 %d：%v", role, r1.StatusCode, b1)
		}
		r2, b2 := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/advance", map[string]any{
			"from": sitBatchID, "to": "生产",
		}, role)
		if r2.StatusCode != http.StatusForbidden {
			t.Fatalf("未授权角色 %q 晋级到生产应 403，实际 %d：%v", role, r2.StatusCode, b2)
		}
	}
	// 严格断言：未授权拒止绝不写任何账本事实（releases / ops / unit 全部零新增）。
	relAfter, _ := h.st.Load(ctx, releasesLog)
	opsAfter, _ := h.st.Load(ctx, store.OpsLog)
	unitAfter, _ := h.st.Load(ctx, "ag-1")
	if len(relAfter) != len(relBefore) || len(opsAfter) != len(opsBefore) || len(unitAfter) != len(unitBefore) {
		t.Fatalf("未授权生产发布不得留任何账本事实：releases %d→%d, ops %d→%d, unit %d→%d",
			len(relBefore), len(relAfter), len(opsBefore), len(opsAfter), len(unitBefore), len(unitAfter))
	}

	// /api/projects/{id}/orch 应同步返回 prodReleaseAuth.allowed=false 与原因。
	_, orchUnauth := h.do(t, http.MethodGet, "/api/projects/p-prod-1/orch", nil, RoleDA)
	pra, _ := orchUnauth["prodReleaseAuth"].(map[string]any)
	if pra == nil || pra["allowed"] != false || !strings.Contains(pra["reason"].(string), "单独授权") {
		t.Fatalf("编排页接口应告知未授权原因：%v", orchUnauth["prodReleaseAuth"])
	}

	// 3. 非 SA 试图授予生产发布权限 -> 403 且零事实。
	rDenied, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
		"targetType": "role", "targetId": "DA", "proj": "p-prod-1", "reason": "自助提权",
	}, RoleDA)
	if rDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("非 SA 授予生产发布权限应 403，实际 %d", rDenied.StatusCode)
	}
	opsCheck, _ := h.st.Load(ctx, store.OpsLog)
	if len(opsCheck) != 0 {
		t.Fatalf("越权授权不得写事实：%d", len(opsCheck))
	}

	// 4. SA 仅给 DA 授予 p-prod-1 的生产发布单独授权。
	rGrant, grantBody := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
		"targetType": "role", "targetId": "DA", "proj": "p-prod-1", "reason": "本次窗口由交付负责人执行生产发布",
	}, RoleSA)
	if rGrant.StatusCode != http.StatusCreated {
		t.Fatalf("SA 授予 DA 生产发布权限应 201，实际 %d：%v", rGrant.StatusCode, grantBody)
	}

	// 核对编排接口：DA 在 p-prod-1 已授权，在 p-prod-2 仍未授权。
	_, orchP1 := h.do(t, http.MethodGet, "/api/projects/p-prod-1/orch", nil, RoleDA)
	if orchP1["prodReleaseAuth"].(map[string]any)["allowed"] != true {
		t.Fatalf("授权后 DA 在 p-prod-1 应 allowed=true：%v", orchP1["prodReleaseAuth"])
	}
	_, orchP2 := h.do(t, http.MethodGet, "/api/projects/p-prod-2/orch", nil, RoleDA)
	if orchP2["prodReleaseAuth"].(map[string]any)["allowed"] != false {
		t.Fatalf("仅授权 p-prod-1 时，DA 在 p-prod-2 仍应 allowed=false：%v", orchP2["prodReleaseAuth"])
	}

	// DA 在 p-prod-1 执行生产发布（纯定义 Agent 单元，无需 Git 评审）→ 201；
	// DA 在 p-prod-2 执行生产发布 → 403；BA 在 p-prod-1 → 403。
	rProdOK, prodBody := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"ag-1"},
	}, RoleDA)
	if rProdOK.StatusCode != http.StatusCreated {
		t.Fatalf("授权后 DA 发 p-prod-1 生产应 201，实际 %d：%v", rProdOK.StatusCode, prodBody)
	}
	rProdAdvOK, advBody := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/advance", map[string]any{
		"from": sitBatchID, "to": "生产",
	}, RoleDA)
	if rProdAdvOK.StatusCode != http.StatusCreated {
		t.Fatalf("授权后 DA 晋级 p-prod-1 到生产应 201，实际 %d：%v", rProdAdvOK.StatusCode, advBody)
	}
	rOtherProj, _ := h.do(t, http.MethodPost, "/api/projects/p-prod-2/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"ag-2"},
	}, RoleDA)
	if rOtherProj.StatusCode != http.StatusForbidden {
		t.Fatalf("跨项目未授权应 403，实际 %d", rOtherProj.StatusCode)
	}
	rOtherRole, _ := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"ag-1"},
	}, RoleBA)
	if rOtherRole.StatusCode != http.StatusForbidden {
		t.Fatalf("其他角色未授权应 403，实际 %d", rOtherRole.StatusCode)
	}

	// 5. SA 撤销 DA 的生产发布授权 → DA 立即再次 403 且零新增 releases 事实。
	rRev, revBody := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release/revoke", map[string]any{
		"targetType": "role", "targetId": "DA", "proj": "p-prod-1", "reason": "发版窗口结束",
	}, RoleSA)
	if rRev.StatusCode != http.StatusOK {
		t.Fatalf("SA 撤销授权应 200，实际 %d：%v", rRev.StatusCode, revBody)
	}
	relBeforeRevCheck, _ := h.st.Load(ctx, releasesLog)
	rBlockedAgain, _ := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"ag-1"},
	}, RoleDA)
	if rBlockedAgain.StatusCode != http.StatusForbidden {
		t.Fatalf("撤销后 DA 发生产应再次 403，实际 %d", rBlockedAgain.StatusCode)
	}
	relAfterRevCheck, _ := h.st.Load(ctx, releasesLog)
	if len(relAfterRevCheck) != len(relBeforeRevCheck) {
		t.Fatalf("撤销后拒止不得写任何发布事实：%d → %d", len(relBeforeRevCheck), len(relAfterRevCheck))
	}

	// 6. 成员级授权与移除成员后自动失效。
	rMem, _ := h.do(t, http.MethodPost, "/api/ops/members", map[string]any{
		"id": "lisi", "name": "李四", "role": "PA", "note": "发布值班",
	}, RoleSA)
	if rMem.StatusCode != http.StatusCreated {
		t.Fatalf("登记成员应 201，实际 %d", rMem.StatusCode)
	}
	rMemGrant, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
		"targetType": "member", "targetId": "lisi", "proj": "p-prod-1", "reason": "临时值班授权",
	}, RoleSA)
	if rMemGrant.StatusCode != http.StatusCreated {
		t.Fatalf("成员级生产发布授权应 201，实际 %d", rMemGrant.StatusCode)
	}
	rPAProd, _ := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"ag-1"},
	}, RolePA)
	if rPAProd.StatusCode != http.StatusCreated {
		t.Fatalf("成员级授权应对所属角色 PA 生效，实际 %d", rPAProd.StatusCode)
	}
	rDelMem, _ := h.do(t, http.MethodDelete, "/api/ops/members/lisi?reason=值班结束", nil, RoleSA)
	if rDelMem.StatusCode != http.StatusOK {
		t.Fatalf("移除成员应 200，实际 %d", rDelMem.StatusCode)
	}
	rPAProdAfter, _ := h.do(t, http.MethodPost, "/api/projects/p-prod-1/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"ag-1"},
	}, RolePA)
	if rPAProdAfter.StatusCode != http.StatusForbidden {
		t.Fatalf("移除成员后对应角色不应继续持有生产发布授权，实际 %d", rPAProdAfter.StatusCode)
	}
}

// TestProjectOpsOverviewPPCAndAudits 验证项目级运营接口 GET /api/projects/{id}/ops：
//   - 发布概况（环境在跑版本、最近批次、失败/回滚记录、缺失证据显式 unknown「判不了」）；
//   - PPC 单元视图三态：「已上线 / 待发布 / 有依赖未上线」及缺失蓝图依赖时的「判不了」提示；
//   - 配置变更审计聚合 ops + integrations + projects + agents（不泄露明文凭据）；
//   - ITSM 预留位置显式标注「未实现」。
func TestProjectOpsOverviewPPCAndAudits(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()

	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-ops-ov", "name": "智慧物业运营项目",
	}); err != nil {
		t.Fatal(err)
	}
	// 单元 A（auth）：PBC，构建并打 tag，将上线到 SIT。
	// 单元 B（order）：PBC，打 tag 但依赖尚未上线的 payment → 有依赖未上线。
	// 单元 C（payment）：PBC，已打 tag、无未满足依赖 → 待发布。
	for _, u := range []struct {
		id, name string
	}{
		{"auth", "认证中心"},
		{"order", "订单中心"},
		{"payment", "支付中心"},
	} {
		registerUnitInProject(t, h.st, u.id, "pbc", "p-ops-ov")
		if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
			"id": u.id, "name": u.name, "kind": "pbc", "proj": "p-ops-ov",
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
	t.Cleanup(pipe.StopAll)

	digest, _, err := pipe.Store.Put(stubHTTPBin())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"auth", "order", "payment"} {
		if _, err := h.st.Append(ctx, id, store.FactCommitCreated, "i3-pipeline", domain.Commit{
			No: "1.0.1", By: "fast", At: "2026-12-23 09:00:00",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, id, store.FactBuildSucceeded, "i3-pipeline", map[string]any{
			"commit": "1.0.1", "digest": digest, "binary": true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Append(ctx, id, store.FactTagCreated, "SA", map[string]any{
			"tag": "v1.0.0", "commit": "1.0.1", "digest": digest,
		}); err != nil {
			t.Fatal(err)
		}
	}

	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)

	// 1. 尚无蓝图边与发布批次时：环境全为 unknown，单元 depKnown=false（依赖判不了）。
	first := getJSON(t, h, api, "/api/projects/p-ops-ov/ops")
	relOv := first["releaseOverview"].(map[string]any)
	for _, raw := range relOv["envs"].([]any) {
		row := raw.(map[string]any)
		if row["health"] != "unknown" || row["reason"] == "" {
			t.Fatalf("无发布批次的环境必须为 unknown 且写明原因：%v", row)
		}
	}
	for _, raw := range first["ppcUnits"].([]any) {
		u := raw.(map[string]any)
		if u["depKnown"] != false || !strings.Contains(u["depReason"].(string), "判不了") {
			t.Fatalf("无蓝图依赖边时应标 depKnown=false 并写判不了：%v", u)
		}
	}

	// 2. 登记蓝图依赖边：order -> payment，payment -> auth。
	rEdge, edgeBody := h.doOn(t, api, http.MethodPut, "/api/projects/p-ops-ov/blueprint/edges", map[string]any{
		"edges": []map[string]string{
			{"from": "order", "to": "payment", "via": "POST /api/pay"},
			{"from": "payment", "to": "auth", "via": "GET /api/token"},
		},
	}, RolePA)
	if rEdge.StatusCode != http.StatusOK {
		t.Fatalf("登记蓝图边应 200，实际 %d：%v", rEdge.StatusCode, edgeBody)
	}

	// 3. 发 auth 到 SIT 并保持运行；再发 auth 到 UAT 然后回滚（产生回滚记录）。
	rSIT, _ := h.doOn(t, api, http.MethodPost, "/api/projects/p-ops-ov/orch/release", map[string]any{
		"env": "SIT", "mode": "full", "units": []string{"auth"},
	}, RoleSA)
	if rSIT.StatusCode != http.StatusCreated {
		t.Fatalf("发布 auth 到 SIT 失败：%d", rSIT.StatusCode)
	}
	rUAT, uatBody := h.doOn(t, api, http.MethodPost, "/api/projects/p-ops-ov/orch/release", map[string]any{
		"env": "UAT", "mode": "full", "units": []string{"auth"},
	}, RoleSA)
	if rUAT.StatusCode != http.StatusCreated {
		t.Fatalf("发布 auth 到 UAT 失败：%d", rUAT.StatusCode)
	}
	rRB, _ := h.doOn(t, api, http.MethodPost, "/api/projects/p-ops-ov/orch/rollback", map[string]any{
		"id": uatBody["id"], "note": "演练回滚",
	}, RoleSA)
	if rRB.StatusCode != http.StatusOK {
		t.Fatalf("回滚 UAT 批次失败：%d", rRB.StatusCode)
	}

	// 4. 写入各类配置变更事实：ops 权限变更、项目仓库绑定、连接器登记、平台员工配置变更。
	_, _ = h.doOn(t, api, http.MethodPost, "/api/ops/members", map[string]any{
		"id": "wangwu", "name": "王五", "role": "DA",
	}, RoleSA)
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectRepoBound, "PA", map[string]any{
		"id": "p-ops-ov", "repo": store.RepoBinding{Provider: "gitlab", Repo: "acme/ops-demo"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, integrationsLog, store.FactConnectorRegistered, "SA", store.Connector{
		ID: "cx-1", Name: "WorkBuddy 演示", Type: "workbuddy", BaseURL: "http://127.0.0.1:9", CredentialMask: "wb****99",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, agentsLog, store.FactWorkerConfigUpdated, "SA", map[string]any{
		"agentId": "x-reviewer", "model": "deepseek-r1",
	}); err != nil {
		t.Fatal(err)
	}

	// 5. 校验完整运营总览。
	full := getJSON(t, h, api, "/api/projects/p-ops-ov/ops")

	// 5a. 发布概况：SIT ok、UAT/预发/生产 unknown；incidents 含 UAT 回滚记录。
	ov := full["releaseOverview"].(map[string]any)
	envMap := map[string]map[string]any{}
	for _, raw := range ov["envs"].([]any) {
		row := raw.(map[string]any)
		envMap[row["env"].(string)] = row
	}
	if envMap["SIT"]["health"] != "ok" {
		t.Fatalf("SIT 正在运行应为 ok：%v", envMap["SIT"])
	}
	if envMap["UAT"]["health"] != "unknown" || envMap["生产"]["health"] != "unknown" {
		t.Fatalf("已回滚与未发布环境必须为 unknown（不判绿）：UAT=%v 生产=%v", envMap["UAT"], envMap["生产"])
	}
	incidents := ov["incidents"].([]any)
	if len(incidents) != 1 || incidents[0].(map[string]any)["status"] != "rolledback" {
		t.Fatalf("应记录 1 条回滚记录：%v", incidents)
	}

	// 5b. PPC 单元视图：auth=online（已上线）、payment=pending（待发布，依赖 auth 已上线）、order=blocked_dep（有依赖未上线：payment）。
	ppcMap := map[string]map[string]any{}
	for _, raw := range full["ppcUnits"].([]any) {
		u := raw.(map[string]any)
		ppcMap[u["id"].(string)] = u
	}
	if ppcMap["auth"]["releaseState"] != "online" || ppcMap["auth"]["releaseStateText"] != "已上线" {
		t.Fatalf("auth 应为已上线：%v", ppcMap["auth"])
	}
	if ppcMap["payment"]["releaseState"] != "pending" || ppcMap["payment"]["releaseStateText"] != "待发布" {
		t.Fatalf("payment 依赖 auth 已上线，应为待发布：%v", ppcMap["payment"])
	}
	if ppcMap["order"]["releaseState"] != "blocked_dep" || ppcMap["order"]["releaseStateText"] != "有依赖未上线" {
		t.Fatalf("order 依赖未上线的 payment，应为有依赖未上线：%v", ppcMap["order"])
	}
	unmet := ppcMap["order"]["unmetDeps"].([]any)
	if len(unmet) != 1 || unmet[0].(map[string]any)["id"] != "payment" {
		t.Fatalf("order 未满足依赖应点名 payment：%v", unmet)
	}

	// 5c. 配置变更审计：聚合了 member / project_config / integration / worker_config。
	audits := full["configAudits"].([]any)
	cats := map[string]bool{}
	for _, raw := range audits {
		rec := raw.(map[string]any)
		cats[rec["category"].(string)] = true
	}
	for _, wantCat := range []string{"member", "project_config", "integration", "worker_config"} {
		if !cats[wantCat] {
			t.Fatalf("配置变更审计缺少类别 %s，实际类别 %v", wantCat, cats)
		}
	}

	// 5d. ITSM 留位：必须显式 implemented=false、statusText=未实现。
	itsm := full["itsm"].(map[string]any)
	if itsm["implemented"] != false || itsm["statusText"] != "未实现" {
		t.Fatalf("ITSM 留位必须显式标注未实现：%v", itsm)
	}
	for _, raw := range itsm["reservedModules"].([]any) {
		m := raw.(map[string]any)
		if m["status"] != "未实现" {
			t.Fatalf("ITSM 预留子模块必须标注未实现：%v", m)
		}
	}

	// 6. 执行侧未接入（Pipe == nil）时，已发布的 SIT 也不能判绿，必须显式 unknown（判不了）。
	srvNoPipe := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	apiNoPipe := httptest.NewServer(srvNoPipe.Handler())
	t.Cleanup(apiNoPipe.Close)
	noPipeView := getJSON(t, h, apiNoPipe, "/api/projects/p-ops-ov/ops")
	for _, raw := range noPipeView["releaseOverview"].(map[string]any)["envs"].([]any) {
		row := raw.(map[string]any)
		if row["env"] == "SIT" && row["health"] != "unknown" {
			t.Fatalf("执行侧未接入时 SIT 必须判不了（unknown），绝不能判绿：%v", row)
		}
	}
}

func toStringSlice(raw any) []string {
	list, _ := raw.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// TestOpsRespectsPrivateWorkspaceBoundary 验证 #IL2RJ6 运营接口与 #IL2RJE 私有工作空间/私有项目权限边界完全兼容：
//   - 非成员访问私有项目的运营读/写接口（/api/projects/{id}/ops、/api/ops/permissions?proj=、
//     /api/ops/permissions/prod-release、/api/ops/permissions/prod-release/revoke、/api/projects/{id}/orch/release）
//     均返回 403 且账本不留事实；
//   - 私有空间中的只读 viewer 可以读运营视图，但不能写入私有项目的生产发布授权（403 且零事实）；
//   - 私有空间中的成员（SA member/admin）可正常读写私有项目的运营与生产发布授权；
//   - 公开项目访问不受影响，且访问公开项目或全局权限接口时不会泄漏非成员不可见的私有项目授权记录。
func TestOpsRespectsPrivateWorkspaceBoundary(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()

	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)

	// 1. PA 创建私有工作空间（初始成员仅 PA=admin），并在其中建私有项目 p-priv；同时建一个公开项目 p-pub。
	rWS, wsBody := h.do(t, http.MethodPost, "/api/workspaces", map[string]any{
		"name": "机密财务团队", "use": "team", "private": true,
	}, RolePA)
	if rWS.StatusCode != http.StatusCreated {
		t.Fatalf("创建私有工作空间失败：%d %v", rWS.StatusCode, wsBody)
	}
	wsID := wsBody["id"].(string)

	// 把 DA 加为普通成员（member），SA 此时尚未加入该私有空间。
	rAddDA, addDABody := h.do(t, http.MethodPost, "/api/workspaces/"+wsID+"/members", map[string]any{
		"kind": "human", "id": "DA", "access": "member",
	}, RolePA)
	if rAddDA.StatusCode != http.StatusCreated {
		t.Fatalf("添加 DA 成员失败：%d %v", rAddDA.StatusCode, addDABody)
	}

	rPriv, privBody := h.do(t, http.MethodPost, "/api/projects", map[string]any{
		"name": "私有核心账务", "ws": wsID, "private": true,
	}, RolePA)
	if rPriv.StatusCode != http.StatusCreated {
		t.Fatalf("创建私有项目失败：%d %v", rPriv.StatusCode, privBody)
	}
	privProj := privBody["id"].(string)
	registerUnitInProject(t, h.st, "priv-ag", "agent", privProj)
	_, _ = h.st.Append(ctx, "priv-ag", store.FactCommitCreated, "i3-pipeline", domain.Commit{No: "1.0.1", By: "fast", At: "2026-12-23 10:00:00"})
	_, _ = h.st.Append(ctx, "priv-ag", store.FactBuildSucceeded, "i3-pipeline", map[string]any{"commit": "1.0.1", "digest": "sha256:priv-ag", "binary": false})
	_, _ = h.st.Append(ctx, "priv-ag", store.FactTagCreated, "PA", map[string]any{"tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:priv-ag"})

	rPub, pubBody := h.do(t, http.MethodPost, "/api/projects", map[string]any{
		"name": "公开示例项目",
	}, RolePA)
	if rPub.StatusCode != http.StatusCreated {
		t.Fatalf("创建公开项目失败：%d %v", rPub.StatusCode, pubBody)
	}
	pubProj := pubBody["id"].(string)

	// 2. 非成员（SA、BA 与未签名访客）访问私有项目的运营读/写接口全部 403 且 ops 账本零事实。
	opsBefore := ledgerLen(t, h.st, store.OpsLog)
	relBefore := ledgerLen(t, h.st, releasesLog)

	for _, role := range []Role{RoleSA, RoleBA, ""} {
		if r, _ := h.do(t, http.MethodGet, "/api/projects/"+privProj+"/ops", nil, role); r.StatusCode != http.StatusForbidden {
			t.Fatalf("非成员 %q 读 /api/projects/%s/ops 应 403，实际 %d", role, privProj, r.StatusCode)
		}
		if r, _ := h.do(t, http.MethodGet, "/api/ops/permissions?proj="+privProj, nil, role); r.StatusCode != http.StatusForbidden {
			t.Fatalf("非成员 %q 读 /api/ops/permissions?proj=%s 应 403，实际 %d", role, privProj, r.StatusCode)
		}
		if r, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
			"targetType": "role", "targetId": "DA", "proj": privProj, "reason": "非成员尝试授权",
		}, role); r.StatusCode != http.StatusForbidden {
			t.Fatalf("非成员 %q 授予私有项目生产发布权应 403，实际 %d", role, r.StatusCode)
		}
		if r, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release/revoke", map[string]any{
			"targetType": "role", "targetId": "DA", "proj": privProj, "reason": "非成员尝试撤销",
		}, role); r.StatusCode != http.StatusForbidden {
			t.Fatalf("非成员 %q 撤销私有项目生产发布权应 403，实际 %d", role, r.StatusCode)
		}
	}
	if got := ledgerLen(t, h.st, store.OpsLog); got != opsBefore {
		t.Fatalf("非成员越权写私有项目生产发布授权不得落事实：before=%d after=%d", opsBefore, got)
	}

	// 3. 成员 DA 可正常读取私有项目的运营总览与权限视图。
	if r, _ := h.do(t, http.MethodGet, "/api/projects/"+privProj+"/ops", nil, RoleDA); r.StatusCode != http.StatusOK {
		t.Fatalf("私有空间成员 DA 读运营总览应 200，实际 %d", r.StatusCode)
	}
	if r, _ := h.do(t, http.MethodGet, "/api/ops/permissions?proj="+privProj, nil, RoleDA); r.StatusCode != http.StatusOK {
		t.Fatalf("私有空间成员 DA 读项目权限视图应 200，实际 %d", r.StatusCode)
	}

	// 4. 将 SA 以只读 viewer 加入私有空间：可读运营总览，但写入该私有项目生产发布授权仍被 403 拦截且不写事实。
	rAddSAViewer, _ := h.do(t, http.MethodPost, "/api/workspaces/"+wsID+"/members", map[string]any{
		"kind": "human", "id": "SA", "access": "viewer",
	}, RolePA)
	if rAddSAViewer.StatusCode != http.StatusCreated {
		t.Fatalf("添加 SA 为 viewer 失败：%d", rAddSAViewer.StatusCode)
	}
	if r, _ := h.do(t, http.MethodGet, "/api/projects/"+privProj+"/ops", nil, RoleSA); r.StatusCode != http.StatusOK {
		t.Fatalf("viewer SA 读私有项目运营总览应 200，实际 %d", r.StatusCode)
	}
	if r, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
		"targetType": "role", "targetId": "DA", "proj": privProj, "reason": "viewer 尝试写",
	}, RoleSA); r.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer SA 写私有项目生产发布授权应 403，实际 %d", r.StatusCode)
	}
	if got := ledgerLen(t, h.st, store.OpsLog); got != opsBefore {
		t.Fatalf("viewer 越权写不得落事实：before=%d after=%d", opsBefore, got)
	}

	// 5. 将 SA 调整为私有空间 member：可正常为私有项目授予生产发布权限。
	rPromoteSA, _ := h.do(t, http.MethodPost, "/api/workspaces/"+wsID+"/members", map[string]any{
		"kind": "human", "id": "SA", "access": "member",
	}, RolePA)
	if rPromoteSA.StatusCode != http.StatusCreated {
		t.Fatalf("调整 SA 为 member 失败：%d", rPromoteSA.StatusCode)
	}
	rGrantPriv, grantPrivBody := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
		"targetType": "role", "targetId": "DA", "proj": privProj, "reason": "私有项目发版授权",
	}, RoleSA)
	if rGrantPriv.StatusCode != http.StatusCreated {
		t.Fatalf("成员 SA 授予私有项目生产发布权应 201，实际 %d：%v", rGrantPriv.StatusCode, grantPrivBody)
	}

	// 6. 非成员 BA 即使获得全局生产发布授权，依然无法对私有项目执行生产发布（403 且零发布事实），
	//    且 BA 访问公开项目运营页或全局权限列表时不会看到私有项目的授权与审计明细。
	rGrantGlobalBA, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release", map[string]any{
		"targetType": "role", "targetId": "BA", "proj": "", "reason": "全局生产授权",
	}, RoleSA)
	if rGrantGlobalBA.StatusCode != http.StatusCreated {
		t.Fatalf("授予 BA 全局生产发布权失败：%d", rGrantGlobalBA.StatusCode)
	}
	rPrivRelBA, _ := h.do(t, http.MethodPost, "/api/projects/"+privProj+"/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"priv-ag"},
	}, RoleBA)
	if rPrivRelBA.StatusCode != http.StatusForbidden {
		t.Fatalf("非成员 BA 即便有全局生产授权，发私有项目仍应 403，实际 %d", rPrivRelBA.StatusCode)
	}
	if got := ledgerLen(t, h.st, releasesLog); got != relBefore {
		t.Fatalf("非成员发私有项目不得写 releases 事实：before=%d after=%d", relBefore, got)
	}

	// 公开项目仍可正常访问，且不泄漏 privProj 的项目级授权与历史。
	rPubOps, pubOpsBody := h.do(t, http.MethodGet, "/api/projects/"+pubProj+"/ops", nil, RoleBA)
	if rPubOps.StatusCode != http.StatusOK {
		t.Fatalf("非私有空间成员 BA 访问公开项目运营页应 200，实际 %d：%v", rPubOps.StatusCode, pubOpsBody)
	}
	pubPerms := pubOpsBody["permissions"].(map[string]any)
	for _, raw := range pubPerms["prodGrants"].([]any) {
		g := raw.(map[string]any)
		if g["proj"] == privProj {
			t.Fatalf("非成员 BA 的公开项目视图不得泄漏私有项目授权：%v", g)
		}
	}
	for _, raw := range pubOpsBody["configAudits"].([]any) {
		rec := raw.(map[string]any)
		if rec["proj"] == privProj {
			t.Fatalf("非成员 BA 的公开项目审计不得泄漏私有项目记录：%v", rec)
		}
	}
	rGlobalPermsBA, globalPermsBA := h.do(t, http.MethodGet, "/api/ops/permissions", nil, RoleBA)
	if rGlobalPermsBA.StatusCode != http.StatusOK {
		t.Fatalf("BA 读全局权限视图应 200，实际 %d", rGlobalPermsBA.StatusCode)
	}
	for _, raw := range globalPermsBA["prodGrants"].([]any) {
		g := raw.(map[string]any)
		if g["proj"] == privProj {
			t.Fatalf("非成员 BA 读 /api/ops/permissions 不得泄漏私有项目授权：%v", g)
		}
	}

	// 7. 成员 DA 对私有项目已获得生产发布授权 → 可正常执行生产发布；SA 撤销后再次 403。
	rPrivRelDA, privRelDABody := h.do(t, http.MethodPost, "/api/projects/"+privProj+"/orch/release", map[string]any{
		"env": "生产", "mode": "full", "units": []string{"priv-ag"},
	}, RoleDA)
	if rPrivRelDA.StatusCode != http.StatusCreated {
		t.Fatalf("私有空间成员 DA 获授权后发生产应 201，实际 %d：%v", rPrivRelDA.StatusCode, privRelDABody)
	}
	rRevPriv, _ := h.do(t, http.MethodPost, "/api/ops/permissions/prod-release/revoke", map[string]any{
		"targetType": "role", "targetId": "DA", "proj": privProj, "reason": "窗口关闭",
	}, RoleSA)
	if rRevPriv.StatusCode != http.StatusOK {
		t.Fatalf("成员 SA 撤销私有项目生产发布授权应 200，实际 %d", rRevPriv.StatusCode)
	}
}
