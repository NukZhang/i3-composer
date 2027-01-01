package bff

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// seedTagCandidate 登记一个已构建、机器测试通过的 PBC，但**不出验收清单**。
// 「没有清单不许打 tag」的用例需要这个前提（#70）。
func seedTagCandidate(t *testing.T, h *harness, id string) {
	t.Helper()
	ctx := t.Context()
	seedCommit(t, h.st, id)
	if _, err := h.st.Append(ctx, id, store.FactTestRun, "x-qa", map[string]any{
		"commit": "1.0.1", "pass": 5, "total": 5, "by": "x-qa",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": id, "name": "收费缴费", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
}

// taggedUnit 造一个可打 tag 的单元：seedTagCandidate 的产物 + 针对这次提交的验收清单。
//
// 清单不能省：没有清单就不许打 tag（#70），夹具少了这一条，
// 后面每一个「打 tag 应成功」的用例都变成了在验错误的前提。
func taggedUnit(t *testing.T, h *harness, id string) {
	t.Helper()
	seedTagCandidate(t, h, id)
	if _, err := h.st.Append(t.Context(), id, store.FactCheckDefined, "x-qa", map[string]any{
		"commit": "1.0.1",
		"items": []domain.Check{
			{ID: "AC-1", N: "健康检查可用", ST: domain.CheckPass, Commit: "1.0.1"},
			{ID: "AC-2", N: "列表可读", ST: domain.CheckPass, Commit: "1.0.1"},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPBCTagRejectsMissingAcceptance(t *testing.T) {
	h := newHarness(t)
	seedTagCandidate(t, h, "fee")
	before, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out["error"]), "验收清单") {
		t.Fatalf("无验收清单时应拒绝打 tag，实际 %d %v", resp.StatusCode, out)
	}
	after, err := h.st.Load(t.Context(), "fee")
	if err != nil || len(after) != len(before) {
		t.Fatalf("拒绝的打 tag 不应增添事实：%v %d → %d", err, len(before), len(after))
	}
}

func TestPBCTagAfterLegacyCheckDefinition(t *testing.T) {
	h := newHarness(t)
	seedTagCandidate(t, h, "fee")
	const head = "1.0.1"
	const tagURL = "/api/units/fee/tag"
	if _, err := h.st.Append(t.Context(), "fee", store.FactCheckDefined, "i3-pipeline", map[string]any{
		"commit": head,
		"items":  []domain.Check{{ID: "AT-01", ST: domain.CheckTodo}},
	}); err != nil {
		t.Fatal(err)
	}
	if resp, out := h.do(t, http.MethodGet, "/api/state?pbc=fee", nil, RoleBA); resp.StatusCode != 200 || out["checkCommit"] != head {
		t.Fatalf("验证页应读到清单绑定的旧提交：%d %v", resp.StatusCode, out["checkCommit"])
	}
	if resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA); resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out["error"]), "还差 1 条") {
		t.Fatalf("补落待验清单仍应阻止打 tag：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/checks/AT-01/decide?pbc=fee",
		map[string]string{"commit": head, "st": "pass"}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("应允许判定绑定同一旧提交的清单：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA); resp.StatusCode != http.StatusCreated || out["commit"] != head {
		t.Fatalf("验收通过后只能固化本次提交：%d %v", resp.StatusCode, out)
	}
}

func TestPBCStructureGateDistinguishesLegacyFromDraft(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	for _, id := range []string{"fee", "draft"} {
		if id == "draft" {
			if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA",
				store.Unit{ID: id, Name: "空白草案", Kind: "pbc"}); err != nil {
				t.Fatal(err)
			}
		}
		resp, out := h.do(t, http.MethodGet, "/api/state?pbc="+id, nil, RoleSA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("读取 %s：%d %v", id, resp.StatusCode, out)
		}
		gates, _ := out["gates"].(map[string]any)["all"].([]any)
		var found bool
		for _, raw := range gates {
			gate := raw.(map[string]any)
			if gate["key"] == "structure" {
				found = gate["unknown"] == true && strings.Contains(fmt.Sprint(gate["detail"]), "判不了")
			}
		}
		if !found {
			t.Errorf("%s 的结构闸应显示判不了：%v", id, gates)
		}
	}
}

func TestPBCStructureGateControlsTag(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check *domain.StructureCheck
		want  string
	}{
		{"结构检查失败", &domain.StructureCheck{Failures: []string{"internal/domain/service.go 的领域层依赖 HTTP 包 net/http"}}, "net/http"},
		{"缺少新版证据", nil, "判不了"},
		{"结构检查通过", &domain.StructureCheck{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			taggedUnit(t, h, "fee")
			seedItem(t, h.st, admittedItem())
			ctx := t.Context()
			appendFact := func(kind string, payload any) {
				t.Helper()
				if _, err := h.st.Append(ctx, "fee", kind, "i3-pipeline", payload); err != nil {
					t.Fatal(err)
				}
			}
			v, err := store.Project("fee", mustLoad(t, h.st))
			if err != nil {
				t.Fatal(err)
			}
			head := v.Commits[0]
			head.No = "1.0.2"
			appendFact(store.FactCommitCreated, store.CommitCreated{
				Commit: head,
				Spec:   &store.SpecCommit{ItemID: "US-01", Round: 1, Revision: 3, Architecture: domain.GoLayeredV1, Structure: tc.check},
				Checks: []domain.Check{{ID: "AC-1", N: "可查询", ST: domain.CheckPass}},
			})
			appendFact(store.FactTestRun, store.TestResult{Commit: head.No, Pass: 4, Total: 4})
			pilotWorkflowState(t, h, domain.SpecDelivery{Round: 1, Stage: domain.SpecVerified, Commit: head.No})
			status, state := h.do(t, http.MethodGet, "/api/state?pbc=fee", nil, RoleSA)
			if status.StatusCode != http.StatusOK {
				t.Fatalf("状态读取失败：%v", state)
			}
			byCommit := state["structureGates"].(map[string]any)
			old := byCommit["1.0.1"].(map[string]any)
			current := byCommit[head.No].(map[string]any)
			if old["unknown"] != true || current["ok"] != (tc.want == "") || (current["unknown"] == true) != (tc.check == nil) {
				t.Fatalf("结构结果必须按提交区分：%v", byCommit)
			}
			before := mustLoad(t, h.st)
			resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
			if tc.want == "" {
				if resp.StatusCode != http.StatusCreated || out["commit"] != head.No {
					t.Fatalf("当前提交结构通过后应能打 tag：%d %v", resp.StatusCode, out)
				}
				return
			}
			detail := fmt.Sprint(out["error"])
			if resp.StatusCode != http.StatusBadRequest || !strings.Contains(detail, "结构约定") || !strings.Contains(detail, tc.want) {
				t.Fatalf("结构闸应说明阻断原因：%d %v", resp.StatusCode, out)
			}
			if after := mustLoad(t, h.st); len(after) != len(before) {
				t.Fatalf("拒绝打 tag 时不应追加事实：%d → %d", len(before), len(after))
			}
		})
	}
}

func TestPBCTagRequiresPassingAcceptanceForCurrentCommit(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	const tagURL = "/api/units/fee/tag"
	const checkURL = "/api/checks/AT-01/decide?pbc=fee"
	seedNewCommit(t, h.st, "fee", "1.0.2")
	addPassingMachineTests := func(commit string) {
		t.Helper()
		if _, err := h.st.Append(t.Context(), "fee", store.FactTestRun, "x-qa", store.TestResult{Commit: commit, Pass: 5, Total: 5}); err != nil {
			t.Fatal(err)
		}
	}
	addPassingMachineTests("1.0.2")
	if resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA); resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out["error"]), "验收清单") {
		t.Fatalf("旧提交已通过的验收不能为新提交打 tag：%d %v", resp.StatusCode, out)
	}

	seedNewCommit(t, h.st, "fee", "1.0.3", domain.Check{ID: "AT-01", N: "验证当前构建", ST: domain.CheckTodo})
	addPassingMachineTests("1.0.3")
	if resp, out := h.do(t, http.MethodPost, checkURL, map[string]string{"commit": "1.0.2", "st": "pass"}, RoleBA); resp.StatusCode != 400 {
		t.Fatalf("旧版本的判定应拒绝：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA); resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out["error"]), "还差 1 条") {
		t.Fatalf("待验收项应阻断打 tag：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, checkURL, map[string]string{
		"commit": "1.0.3", "st": "fail", "title": "验收失败", "steps": "查看构建产物",
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("BA 提交当前版本的验收缺陷：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA); resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out["error"]), "还差 1 条") {
		t.Fatalf("失败的验收项应阻断打 tag：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, checkURL, map[string]string{"commit": "1.0.3", "st": "pass"}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("BA 判定当前提交：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA); resp.StatusCode != 201 || out["commit"] != "1.0.3" {
		t.Fatalf("当前提交全部通过后应能打 tag：%d %v", resp.StatusCode, out)
	}
}

func TestPBCTagRejectsUncommittedDraft(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	resp, draft := h.do(t, http.MethodPost, "/api/artifacts?pbc=fee", map[string]any{
		"artifact": "code", "files": map[string]string{"main.go": "package main\nfunc main(){}\n"},
	}, RoleDA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存草稿：%d %v", resp.StatusCode, draft)
	}
	want := "code " + fmt.Sprint(draft["version"])
	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out["error"]), want) {
		t.Errorf("未提交草稿应阻止打 tag 并给出版本 %q：%d %v", want, resp.StatusCode, out)
	}
	facts, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Type == store.FactGateEvaluated || fact.Type == store.FactTagCreated {
			t.Errorf("拒绝打 tag 不应写入 %s", fact.Type)
		}
	}
}

func TestLegacyAgentAcceptanceDoesNotRequireCommit(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "qa")
	// 旧 Agent 的构成只在单元登记表中；本单元日志没有 unit.created。
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", map[string]string{
		"id": "qa", "kind": "agent", "agentId": "qa-agent",
	}); err != nil {
		t.Fatal(err)
	}
	seedNewCommit(t, h.st, "qa", "1.0.2")
	// 清单沿用 taggedUnit 的 AC-1：Agent 不要求判定时带 commit（旧口径）。
	if resp, out := h.do(t, http.MethodPost, "/api/checks/AC-1/decide?pbc=qa", map[string]string{"st": "pass"}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("旧 Agent 仍能判定已有清单：%d %v", resp.StatusCode, out)
	}
}

// 打 tag 成功时，闸门要定格成事实；回放能读到「当时」的那组闸。
func TestTagRecordsGateEvaluation(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")

	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("SA 打 tag 应 201，实际 %d %v", resp.StatusCode, out)
	}
	tag, _ := out["tag"].(string)
	if tag == "" {
		t.Fatal("应返回 tag 号")
	}

	// 账本里 gate.evaluated 紧挨着 tag.created：先证据、后凭据。
	_, fl := h.do(t, http.MethodGet, "/api/facts?pbc=fee", nil, RoleSA)
	facts, _ := fl["facts"].([]any)
	// /api/facts 新的在前。
	var order []string
	for _, raw := range facts {
		order = append(order, raw.(map[string]any)["type"].(string))
	}
	if len(order) < 2 {
		t.Fatalf("至少应有两条事实（闸 + tag），实际 %v", order)
	}
	if order[1] != store.FactGateEvaluated || order[0] != store.FactTagCreated {
		t.Fatalf("应是 gate.evaluated → tag.created 紧邻，实际前两条 %v", order[:2])
	}

	resp, rv := h.do(t, http.MethodGet, "/api/units/fee/replay?tag="+tag, nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("已打 tag 的单元回放应 200，实际 %d %v", resp.StatusCode, rv)
	}
	gates, _ := rv["gates"].([]any)
	if len(gates) != 9 {
		t.Fatalf("回放应给出打 tag 时的九条闸，实际 %v", rv["gates"])
	}
	// 这套样例的代码制品没有文件内容：第五闸判不了，但必须出现在回放里，
	// 不能因为「判不了」就从证据里消失。
	unknown := map[string]bool{}
	var specSeen, e2eSeen bool
	for _, g := range gates {
		if m, ok := g.(map[string]any); ok && m["unknown"] == true && m["ok"] == true {
			unknown[fmt.Sprint(m["key"])] = true
		}
		if m, _ := g.(map[string]any); m["key"] == "e2e" {
			e2eSeen = m["unknown"] == true && m["ok"] == true
		}
		if m, _ := g.(map[string]any); m["key"] == "spec" {
			specSeen = true
			if m["unknown"] != true {
				t.Fatalf("没有代码内容时「符合规格」应判不了，实际 %v", m)
			}
		}
	}
	if !unknown["security"] || !unknown["contract_dapr"] {
		t.Fatalf("未实测的联合闸与安全闸应保留判不了：%v", gates)
	}
	if !e2eSeen {
		t.Fatalf("未运行浏览器验收时应保留判不了的 E2E 闸：%v", gates)
	}
	if !specSeen {
		t.Fatalf("回放的闸表里必须有「符合规格」这一条：%v", rv["gates"])
	}
	if rv["gatesNote"] != nil {
		t.Fatalf("有落账的闸就不该给「没有记录」的说明：%v", rv["gatesNote"])
	}
	// 回放要带上打 tag 那一刻的清单，并且说清它验的是哪个提交（#70）。
	checks, ok := rv["checks"].([]any)
	if !ok || len(checks) != 2 {
		t.Fatalf("回放应带上当时的两条验收，实际 %v", rv["checks"])
	}
	if c, _ := checks[0].(map[string]any); c["st"] != domain.CheckPass || c["commit"] != "1.0.1" {
		t.Fatalf("回放的验收要保留当时的结论并绑定当时的提交，实际 %v", checks[0])
	}
	if _, ok := rv["facts"].([]any); !ok {
		t.Fatalf("回归窗口的事实应是数组，实际 %v", rv["facts"])
	}
	if test, _ := rv["test"].(map[string]any); test == nil || test["total"].(float64) != 5 {
		t.Fatalf("回放要带上当时的测试结论，实际 %v", rv["test"])
	}
	if rv["commit"] != "1.0.1" || rv["tag"] != tag {
		t.Fatalf("回放的 tag/commit 不对：%v", rv)
	}
}

// 回放之后账本又有新事实：全量投影变了，回放窗口不变。
func TestReplayIgnoresFactsAfterTag(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("打 tag 失败：%d %v", resp.StatusCode, out)
	}
	tag, _ := out["tag"].(string)

	// tag 之后再来一次提交。
	seedNewCommit(t, h.st, "fee", "1.0.2")

	resp, rv := h.do(t, http.MethodGet, "/api/units/fee/replay?tag="+tag, nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("回放应 200，实际 %d %v", resp.StatusCode, rv)
	}
	if rv["commit"] != "1.0.1" {
		t.Fatalf("回放应停在打 tag 那次提交 1.0.1，实际 %v", rv["commit"])
	}
	commits, _ := rv["commits"].([]any)
	if len(commits) != 1 {
		t.Fatalf("回放窗口里只该有 1 次提交，实际 %d", len(commits))
	}

	// 而此刻的全量投影已经前进到 1.0.2。
	_, st := h.do(t, http.MethodGet, "/api/state?pbc=fee", nil, RoleBA)
	cur, _ := st["commits"].([]any)
	if len(cur) == 0 || cur[0].(map[string]any)["no"] != "1.0.2" {
		t.Fatalf("现在的投影应是 1.0.2，实际 %v", cur)
	}
}

// 不指定 tag 时取最近一次；单元不存在 404；没打过 tag 400 且说清是哪种。
func TestReplayErrorCases(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	if resp, out := h.do(t, http.MethodPost, "/api/units/fee/tag", nil, RoleSA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("打 tag 失败：%v %v", resp.StatusCode, out)
	}

	// 不指定 tag：默认最近一次。
	resp, rv := h.do(t, http.MethodGet, "/api/units/fee/replay", nil, RoleBA)
	if resp.StatusCode != http.StatusOK || rv["tag"] == "" {
		t.Fatalf("不指定 tag 时应回放最近一次，实际 %d %v", resp.StatusCode, rv)
	}

	// 单元不存在 → 404。
	resp, out := h.do(t, http.MethodGet, "/api/units/nope/replay", nil, RoleBA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的单元应 404，实际 %d %v", resp.StatusCode, out)
	}

	// 单元存在但没打过 tag → 400，且说清是「还没打」。
	if err := h.st.Ensure(t.Context(), unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "raw", "name": "还没交付", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	resp, out = h.do(t, http.MethodGet, "/api/units/raw/replay", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("没打过 tag 的单元应 400，实际 %d %v", resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); msg == "" || !strings.Contains(msg, "还没打过 tag") {
		t.Fatalf("400 要说清是「还没打 tag」，实际 %q", msg)
	}

	// 指定了不存在的 tag → 400，并把可选 tag 列出来。
	resp, out = h.do(t, http.MethodGet, "/api/units/fee/replay?tag=v9.9.9", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("不存在的 tag 应 400，实际 %d %v", resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "v9.9.9") || !strings.Contains(msg, "v1.0.0") {
		t.Fatalf("400 要点名缺哪个 tag、有哪些可选，实际 %q", msg)
	}
}

// 「当时的闸没落账」时如实说没有，不拿今天的账本重算冒充当时。
func TestReplayWithoutGateFactSaysSo(t *testing.T) {
	h := newHarness(t)
	// 手工落一个 tag.created，不带 gate.evaluated——模拟升级前的老账本。
	ctx := t.Context()
	seedCommit(t, h.st, "fee")
	if _, err := h.st.Append(ctx, "fee", store.FactTagCreated, "seed", map[string]any{
		"tag": "v1.0.0", "commit": "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费缴费", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}

	resp, rv := h.do(t, http.MethodGet, "/api/units/fee/replay", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("回放应 200，实际 %d %v", resp.StatusCode, rv)
	}
	if rv["gates"] != nil {
		t.Fatalf("没有落账就不该给出闸门，实际 %v", rv["gates"])
	}
	note, _ := rv["gatesNote"].(string)
	if !strings.Contains(note, "没有记录") {
		t.Fatalf("要说明「当时没记录闸门」，实际 %q", note)
	}
}

func seedNewCommit(t *testing.T, st *store.Store, pbc, no string, checks ...domain.Check) {
	t.Helper()
	ctx := t.Context()
	tree := map[domain.Artifact]string{}
	for _, a := range domain.Order {
		tree[a] = "1.0.1"
	}
	c := domain.Commit{No: no, Tree: tree, By: "x-fe", At: "11-26 12:00", Type: "feature",
		TreeSHA: domain.TreeSHA(tree), Digest: "sha256:seed"}
	if _, err := st.Append(ctx, pbc, store.FactCommitCreated, "x-fe", store.CommitCreated{Commit: c, Checks: checks}); err != nil {
		t.Fatal(err)
	}
}
