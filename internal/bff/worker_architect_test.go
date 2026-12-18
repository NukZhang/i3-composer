package bff

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 系统架构师 x-architect 的注册与派单（IL48ZS 阶段 P3）。
//
// 要证明的三件事：
//  1. AD 生成归 x-architect，且在 BFF（AI 生成草稿）与 Workflow（交付活动）
//     两条路径上都是同一份派单；
//  2. 架构师停用时 AD 生成被明确拒绝并点名 x-architect，不静默回落到 x-fe；
//  3. x-fe / x-qa 停用时 Code / AT 同样被拒绝——派单换人不等于放宽启停检查。

func disableWorker(t *testing.T, h *harness, id string) {
	t.Helper()
	resp, out := h.do(t, http.MethodPatch, "/api/workers/"+id+"/config", map[string]any{"enabled": false}, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("停用 %s 失败：%d %v", id, resp.StatusCode, out)
	}
}

// adDraftFixture 准备「已确认 BRD + 已确认 PRD」的单元，AD 生成的前置输入齐全。
//
// aiDraftFixture 会顺带建一个不用的单元：这里借它拿项目，再建本用例自己的单元，
// 免得两个用例之间因为单元 ID 相同而互相污染。
func adDraftFixture(t *testing.T, h *harness) (string, string, string) {
	t.Helper()
	proj, unit := aiDraftFixture(t, h)
	unit = unit + "-ad"
	resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": unit, "name": "收费单元 AD", "kind": "pbc", "proj": proj,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("建单元失败：%d %v", resp.StatusCode, out)
	}
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询与缴费")
	aiDraftAccepted(t, h, unit, domain.PRD, "1.0.2", "# PRD\n\n## 1. 目标\n账单查询\n## 2. 流程\n登录后查询")
	return proj, unit, brd
}

// 停用架构师后，AD 生成在受理前就被拒绝，原因点名 x-architect 与停用，
// 且不调用模型、不落任何 AD 版本——回落到 x-fe 会让「谁设计了这份架构」失去可查性。
func TestArchitectDisabledBlocksADGeneration(t *testing.T) {
	h := newHarness(t)
	llm := &aiDraftLLM{reply: aiDraftADReply}
	h.bff.WorkerModel = llm.start(t)
	proj, unit, brd := adDraftFixture(t, h)
	disableWorker(t, h, "x-architect")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "ad"),
		map[string]string{"brdVersion": brd, "prdVersion": "1.0.2"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest {
		t.Fatalf("停用架构师后 AD 生成应 400，实际 %d：%v", code, out)
	}
	if !strings.Contains(msg, "x-architect") || !strings.Contains(msg, "停用") {
		t.Fatalf("拒绝原因必须点名 x-architect 已停用：%q", msg)
	}
	if strings.Contains(msg, "x-fe") {
		t.Fatalf("不得静默转派给 x-fe：%q", msg)
	}
	if llm.prompt() != "" {
		t.Fatal("停用后不应调用模型")
	}
	if n := aiDraftCount(t, h, unit, domain.AD); n != 0 {
		t.Fatalf("被拒的生成不应落 AD 版本，实际 %d 条", n)
	}
}

// 启用架构师时，AD 生成按 x-architect 归口：运行历史里记的是它，不是 x-fe。
func TestArchitectOwnsADDraftRuns(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftADReply}).start(t)
	proj, unit, brd := adDraftFixture(t, h)

	if err := aiDraftWait(t, h, func() {
		code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "ad"),
			map[string]string{"brdVersion": brd, "prdVersion": "1.0.2"}, RolePA)
		if code != http.StatusAccepted {
			t.Fatalf("发起 AD 生成应 202：%d %v", code, out)
		}
	}); err != nil {
		t.Fatalf("AD 生成不应失败：%v", err)
	}
	if n := aiDraftCount(t, h, unit, domain.AD); n != 1 {
		t.Fatalf("应落一版 AD 草稿，实际 %d 条", n)
	}

	arch := fetchWorkerActivityItem(t, h, "x-architect")
	stats, _ := arch["stats"].(map[string]any)
	if stats["totalRuns"] != float64(1) {
		t.Fatalf("AD 生成应记到 x-architect 名下：%v", stats)
	}
	fe := fetchWorkerActivityItem(t, h, "x-fe")
	feStats, _ := fe["stats"].(map[string]any)
	if feStats["totalRuns"] != float64(0) {
		t.Fatalf("AD 生成不应再记到 x-fe 名下：%v", feStats)
	}
}

// 停用测试工程师后 AT 生成同样被拒绝并点名 x-qa（派单换人不放宽启停检查）。
func TestQADisabledBlocksATGeneration(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftATReply}).start(t)
	proj, unit, brd := adDraftFixture(t, h)
	aiDraftAccepted(t, h, unit, domain.AD, "1.0.2", aiDraftADReply)
	disableWorker(t, h, "x-qa")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "at"),
		map[string]string{"brdVersion": brd, "prdVersion": "1.0.2"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "x-qa") || !strings.Contains(msg, "停用") {
		t.Fatalf("停用 x-qa 后 AT 生成应被拒并点名：%d %v", code, out)
	}
	if n := aiDraftCount(t, h, unit, domain.AT); n != 0 {
		t.Fatalf("被拒的生成不应落 AT 版本，实际 %d 条", n)
	}
}

// wfArtifactsWithDisabled 准备一个已登记的交付单元，停用指定员工后跑一次 GenArtifacts。
func wfArtifactsWithDisabled(t *testing.T, h *harness, unit, disabled string) wf.StepResult {
	t.Helper()
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: unit, Name: "架构派单单元", Kind: "pbc", Proj: store.DefaultProject,
	}); err != nil {
		t.Fatal(err)
	}
	disableWorker(t, h, disabled)
	acts := &wf.Activities{D: wf.Deps{Log: h.st, SpecKit: h.bff.SpecKitRunner()}}
	res, err := acts.GenArtifacts(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: "US-01", PBC: unit, Title: "新增账单界面", Type: "feature"},
		Step:  0,
		OpID:  "op-gen-" + unit,
	})
	if err != nil {
		t.Fatalf("GenArtifacts 返回错误：%v", err)
	}
	return res
}

// Workflow 侧的 AD 生成同样归 x-architect：停用它后 GenArtifacts 在 AD 这一步受控阻断，
// 不生成 AD、也不拿 x-fe 顶替。
func TestWorkflowADGenerationBlockedByArchitectDisable(t *testing.T) {
	h := newHarness(t)
	seedAllPlatformWorkersForDispatch(t, h.st)
	res := wfArtifactsWithDisabled(t, h, "pbc-arch-ad", "x-architect")
	if res.OK || !strings.Contains(res.Detail, "x-architect") {
		t.Fatalf("停用架构师后 GenArtifacts 应在 AD 处阻断并点名 x-architect：%+v", res)
	}

	facts, err := h.st.Load(t.Context(), "pbc-arch-ad")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project("pbc-arch-ad", facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Versions[domain.AD]) != 0 {
		t.Fatalf("被阻断时不应生成 AD 版本：%+v", v.Versions[domain.AD])
	}
}

// Workflow 侧的 Code 生成仍归 x-fe：停用 x-fe 后在 Code 这一步受控阻断并点名。
func TestWorkflowCodeGenerationBlockedByFEDisable(t *testing.T) {
	h := newHarness(t)
	seedAllPlatformWorkersForDispatch(t, h.st)
	res := wfArtifactsWithDisabled(t, h, "pbc-arch-code", "x-fe")
	if res.OK || !strings.Contains(res.Detail, "x-fe") {
		t.Fatalf("停用 x-fe 后 GenArtifacts 应在 Code 处阻断并点名 x-fe：%+v", res)
	}
	facts, err := h.st.Load(t.Context(), "pbc-arch-code")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project("pbc-arch-code", facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Versions[domain.Code]) != 0 {
		t.Fatalf("被阻断时不应生成代码版本：%+v", v.Versions[domain.Code])
	}
}

// 模型网关未配置时，两条入口都要说清缺什么，不能假装架构师已经工作。
func TestArchitectADGenerationRequiresModelGateway(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = nil
	proj, unit, brd := adDraftFixture(t, h)

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "ad"),
		map[string]string{"brdVersion": brd, "prdVersion": "1.0.2"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "未配置 AI 模型网关") {
		t.Fatalf("未配置模型应 400 并说明：%d %v", code, out)
	}

	if n := aiDraftCount(t, h, unit, domain.AD); n != 0 {
		t.Fatalf("未配置模型不应落版本")
	}
}

// 工作台与运行历史看得到新员工：/api/workers/activity 按 PlatformWorkerIDs 遍历，
// 新增 x-architect 后要出现在清单里，且没有执行记录时「当前任务」如实判不了，
// 不是编一个空任务。
func TestArchitectVisibleInWorkerActivity(t *testing.T) {
	h := newHarness(t)
	item := fetchWorkerActivityItem(t, h, "x-architect")
	if item["name"] != "X-系统架构师" || item["role"] != "架构_worker" {
		t.Fatalf("x-architect 的展示元数据不对：%v", item)
	}
	if spe, _ := item["spe"].(string); !strings.Contains(spe, "AD") {
		t.Fatalf("职责摘要应说明 AD 设计：%v", spe)
	}
	if prompt, _ := item["prompt"].(string); strings.TrimSpace(prompt) == "" {
		t.Fatalf("应带基础职责提示词：%v", item)
	}
	task, ok := item["currentTask"].(map[string]any)
	if !ok || task["unknown"] != true || task["reason"] == "" {
		t.Fatalf("没有执行记录时应如实判不了：%v", item["currentTask"])
	}
	hist, body := doServerJSON(t, h.bff, http.MethodGet, "/api/workers/x-architect/history", RoleDA)
	if hist.StatusCode != http.StatusOK {
		t.Fatalf("读取 x-architect 运行历史应 200：%d %v", hist.StatusCode, body)
	}
	if body["agentId"] != "x-architect" || body["total"] != float64(0) {
		t.Fatalf("历史回执应点名架构师且没有记录：%v", body)
	}
}
