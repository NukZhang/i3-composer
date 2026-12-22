package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 分阶段设计的 HTTP 面（Gitee #IL48ZS T3 / 本单阶段 P4）。
//
// 这组用例只核受理与读取：启动要过权限、架构师启停与模型网关三道闸；
// 同一输入重复启动复用同一次运行；读取按项目隔离；取消先落事实再终止实例。
// 生成本身在 wf 的阶段 Activity 里，由那边的夹具模型证明。

// designFixture 准备「项目 + 已确认 BRD」，并给服务注入一个可用的模型客户端。
// 第二个返回值是 BRD 版本号：版本号由保存时分配，不能写死成 0.1。
func designFixture(t *testing.T, h *harness) (string, string) {
	t.Helper()
	proj := newBRDProject(t, h, "分阶段设计项目")
	v := aiDraftConfirmedBRD(t, h, proj, "# 园区运维需求\n\n## 业务需求\n\n- 承包商提交完工申请，运行主管验收\n")
	if h.bff.WorkerModel == nil {
		llm := &aiDraftLLM{reply: `{"domains":[]}`}
		h.bff.WorkerModel = llm.start(t)
	}
	return proj, v
}

// designInstances 读出 fakeDapr 收到的全部工作流实例号（按调用顺序）。
func designInstances(t *testing.T, h *harness) []string {
	t.Helper()
	h.fake.mu.Lock()
	defer h.fake.mu.Unlock()
	var out []string
	for _, c := range h.fake.calls {
		// 记的是完整 RequestURI：启动路径后面跟着 ?instanceID=...
		if !strings.Contains(c, "/workflows/") || !strings.Contains(c, "/start") {
			continue
		}
		_, query, ok := strings.Cut(c, "instanceID=")
		if !ok {
			t.Fatalf("启动调用没有 instanceID：%s", c)
		}
		out = append(out, query)
	}
	return out
}

// blockDesignRun 把一次运行收口成 blocked：手工落阶段失败 + 运行收口两条事实。
// 这是「Activity 跑失败」在同一本账上的等价形状；本文件只验受理分流，不重跑阶段。
func blockDesignRun(t *testing.T, h *harness, proj, runID, stage string) {
	t.Helper()
	ctx := t.Context()
	log := h.bff.sharedLog()
	if _, err := log.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFailed, "x-architect",
		domain.ADDesignStageFact{
			RunID: runID, ProjectID: proj, Stage: stage, State: "failed",
			Issues: []domain.DesignIssue{{Code: "STAGE_REQUIRED_BLOCK_EMPTY", Path: "pbcs",
				Severity: domain.ADSeverityBlock, Text: "空"}},
			Detail: "阶段 " + stage + " 有阻断项",
		}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect",
		domain.ADDesignRunResult{RunID: runID, ProjectID: proj, State: domain.ADDesignStateBlocked,
			Stage: stage, Detail: "阶段 " + stage + " 有阻断项"}); err != nil {
		t.Fatal(err)
	}
}

// finishDesignRunAs 把一次运行收口成指定终态。
func finishDesignRunAs(t *testing.T, h *harness, proj, runID, state string) {
	t.Helper()
	if _, err := h.bff.sharedLog().Append(t.Context(), store.ADDesignLedger,
		store.FactADDesignRunFinished, "x-architect", domain.ADDesignRunResult{
			RunID: runID, ProjectID: proj, State: state, Stage: "F",
		}); err != nil {
		t.Fatal(err)
	}
}

func TestStartDesignRunAcceptsAndSchedules(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v, "scope": "system"}, RolePA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("应受理设计运行：%d %v", resp.StatusCode, out)
	}
	if out["started"] != true || out["runId"] == "" {
		t.Fatalf("受理回执应带 runId：%v", out)
	}
	if !h.fake.tookCall("/workflows/") {
		t.Fatal("受理后必须真的调度工作流实例")
	}
	// 同一输入重复启动：复用同一次运行，不再起新实例。
	before := len(designInstances(t, h))
	resp, out = h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v, "scope": "system"}, RolePA)
	if resp.StatusCode != http.StatusOK || out["started"] != false {
		t.Fatalf("重复启动应复用已有运行：%d %v", resp.StatusCode, out)
	}
	if after := len(designInstances(t, h)); after != before {
		t.Fatalf("重复启动不应再调度实例：%d → %d", before, after)
	}
}

func TestStartDesignRunRejectsWithoutWorkerOrModel(t *testing.T) {
	h := newHarness(t)
	proj := newBRDProject(t, h, "停用架构师的项目")
	aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 业务需求\n\n- 承包商提交完工申请\n")
	h.bff.WorkerModel = (&aiDraftLLM{reply: "{}"}).start(t)
	disableWorker(t, h, "x-architect")
	code, out := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": "0.1"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "x-architect") {
		t.Fatalf("架构师停用后应拒绝并点名 x-architect：%d %v", code, out)
	}

	h2 := newHarness(t)
	proj2 := newBRDProject(t, h2, "无模型的项目")
	aiDraftConfirmedBRD(t, h2, proj2, "# 需求\n\n## 业务需求\n\n- 承包商提交完工申请\n")
	h2.bff.WorkerModel = nil
	code, out = brdRawStatus(t, h2, http.MethodPost, "/api/projects/"+proj2+"/design/runs",
		map[string]string{"brdVersion": "0.1"}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "模型网关") {
		t.Fatalf("没有模型网关时应拒绝并说明：%d %v", code, out)
	}
}

func TestStartDesignRunValidatesScopeAndBRD(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	code, out := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": v, "scope": "fee"}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "设计范围") {
		t.Fatalf("非法范围应拒绝：%d %v", code, out)
	}
	code, out = brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": "9.9"}, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("不存在的 BRD 版本应 404：%d %v", code, out)
	}
	// 无签名会话不能启动。
	code, out = brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": v}, "")
	if code != http.StatusForbidden {
		t.Fatalf("无签名会话应 403：%d %v", code, out)
	}
}

func TestDesignRunReadAndCancel(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("应受理：%d %v", resp.StatusCode, out)
	}
	runID, _ := out["runId"].(string)
	if runID == "" {
		t.Fatal("回执缺 runId")
	}
	// 手工落一条阶段事实，读取应能带出来（本阶段没有工作台，读接口就是证据面）。
	ctx := t.Context()
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect",
		map[string]any{"runId": runID, "projectId": proj, "scope": "system", "brdVersion": "0.1",
			"brdDigest": "sha256:x", "specVersion": "ad-spec-2026-12-1", "schemaVersion": 2,
			"agentId": "x-architect", "model": "m", "stage": "A", "state": "running"}); err != nil {
		t.Fatal(err)
	}
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/design/runs", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取运行列表失败：%d %v", resp.StatusCode, out)
	}
	runs, _ := out["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("应读到一条运行：%v", out)
	}
	first, _ := runs[0].(map[string]any)
	if first["state"] != "running" || first["run"] == nil {
		t.Fatalf("运行状态与输入快照都应返回：%v", first)
	}
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/design/runs/"+runID, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取单次运行失败：%d %v", resp.StatusCode, out)
	}

	// 取消：落取消事实，并尝试终止实例。
	resp, out = h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs/"+runID+"/cancel",
		map[string]string{"reason": "范围变了"}, RolePA)
	if resp.StatusCode != http.StatusOK || out["canceled"] != true {
		t.Fatalf("取消应成功：%d %v", resp.StatusCode, out)
	}
	facts, err := h.st.Load(ctx, store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	canceled := 0
	for _, f := range facts {
		if f.Type == store.FactADDesignRunCanceled {
			canceled++
			var p map[string]any
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p["reason"] != "范围变了" {
				t.Fatalf("取消原因应落账：%v", p)
			}
		}
	}
	if canceled != 1 {
		t.Fatalf("应落一条取消事实，实际 %d", canceled)
	}
	// 再取消一次：已取消的运行不能再取消。
	code, out := brdRawStatus(t, h, http.MethodPost,
		"/api/projects/"+proj+"/design/runs/"+runID+"/cancel", nil, RolePA)
	if code != http.StatusBadRequest {
		t.Fatalf("重复取消应拒绝：%d %v", code, out)
	}
}

// 续跑：blocked 的运行带对阶段的 resumeFrom，必须真的起一个新实例。
//
// 缺陷背景（PR !230 复核）：幂等分支原本排在调度前，只要运行存在就 200，
// blocked 的运行永远重启不了。这里逐条盯住分流后的五个分支。
func TestDesignResumeFromBlockedSchedulesNewInstance(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("应受理：%d %v", resp.StatusCode, out)
	}
	runID, _ := out["runId"].(string)
	first := designInstances(t, h)
	if len(first) != 1 {
		t.Fatalf("首次受理应调度一个实例，实际 %v", first)
	}

	blockDesignRun(t, h, proj, runID, "C")

	resp, out = h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v, "resumeFrom": "C"}, RolePA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("blocked 运行带正确 resumeFrom 应受理续跑：%d %v", resp.StatusCode, out)
	}
	if out["started"] != true || out["resumed"] != true || out["resumeFrom"] != "C" {
		t.Fatalf("续跑回执应标明 resumed：%v", out)
	}
	instances := designInstances(t, h)
	if len(instances) != 2 {
		t.Fatalf("续跑应真的再调度一个实例，实际 %v", instances)
	}
	if instances[1] == instances[0] {
		t.Fatalf("续跑必须换实例号，否则 Activity 的 OpID 会被去重吞掉：%s", instances[1])
	}
	if want := designRetryInstance(runID, 1); instances[1] != want {
		t.Fatalf("续跑实例号应按「这次运行第几次重试」编号：want %s got %s", want, instances[1])
	}
	// 调度出去的输入必须带着 resumeFrom，否则新实例会从 A 重跑。
	var in wf.DesignRunInput
	if err := json.Unmarshal(h.fake.wfInputs[len(h.fake.wfInputs)-1], &in); err != nil {
		t.Fatal(err)
	}
	if in.RunID != runID || in.ResumeFrom != "C" {
		t.Fatalf("续跑输入应保持同一 runId 并从 C 起跑：%+v", in)
	}
	// 续跑不重写 started：输入快照属于这次运行，续跑沿用同一份。
	starts := 0
	facts, err := h.st.Load(t.Context(), store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Type == store.FactADDesignRunStarted {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("续跑不应重复写开始事实，实际 %d 条", starts)
	}
	// 续跑受理后应立即把总览运行状态从 blocked 翻回 running，禁用重复续跑并触发页面轮询（#IL53N2）。
	resp, ov := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("续跑后读取总览失败：%d %v", resp.StatusCode, ov)
	}
	dr := ov["designRun"].(map[string]any)
	acts := ov["actions"].(map[string]any)
	if dr["status"] != "running" || dr["stage"] != "C" || acts["canResume"] != false {
		t.Fatalf("续跑受理后总览应立即显示 running(C) 且禁止重复点击继续：run=%v actions=%v", dr, acts)
	}
}

// blocked 但没带 resumeFrom：400 并点名停下的阶段，不调度。
func TestDesignBlockedWithoutResumeFromRejects(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	_, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	runID, _ := out["runId"].(string)
	blockDesignRun(t, h, proj, runID, "C")
	before := len(designInstances(t, h))

	code, out := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": v}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "resumeFrom=C") {
		t.Fatalf("blocked 未带 resumeFrom 应 400 并点名阶段：%d %v", code, out)
	}
	if after := len(designInstances(t, h)); after != before {
		t.Fatalf("拒绝时不应调度：%d → %d", before, after)
	}
}

// blocked 但 resumeFrom 指向别的阶段：400，不调度。
func TestDesignBlockedWithWrongResumeFromRejects(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	_, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	runID, _ := out["runId"].(string)
	blockDesignRun(t, h, proj, runID, "C")
	before := len(designInstances(t, h))

	code, out := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": v, "resumeFrom": "D"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "resumeFrom=C") {
		t.Fatalf("resumeFrom 对不上应 400 并给出正确阶段：%d %v", code, out)
	}
	if after := len(designInstances(t, h)); after != before {
		t.Fatalf("拒绝时不应调度：%d → %d", before, after)
	}
}

// 运行不存在却带 resumeFrom：受理处就拒，别让它跑到半路才落一个像设计失败的 blocked。
func TestDesignResumeFromOnNewRunRejects(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	code, out := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]string{"brdVersion": v, "resumeFrom": "E"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "只能用于续跑") {
		t.Fatalf("新运行带 resumeFrom 应 400：%d %v", code, out)
	}
	if n := len(designInstances(t, h)); n != 0 {
		t.Fatalf("拒绝时不应调度，实际 %d 次", n)
	}
}

// 已结束（done / failed / canceled）的运行：200 started=false，不调度。
func TestDesignFinishedStatesAreNotRelaunched(t *testing.T) {
	for _, state := range []string{domain.ADDesignStateDone, domain.ADDesignStateFailed} {
		t.Run(state, func(t *testing.T) {
			h := newHarness(t)
			proj, v := designFixture(t, h)
			_, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
				map[string]any{"brdVersion": v}, RolePA)
			runID, _ := out["runId"].(string)
			finishDesignRunAs(t, h, proj, runID, state)
			before := len(designInstances(t, h))
			resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
				map[string]any{"brdVersion": v}, RolePA)
			if resp.StatusCode != http.StatusOK || out["started"] != false {
				t.Fatalf("%s 的运行应 200 started=false：%d %v", state, resp.StatusCode, out)
			}
			if after := len(designInstances(t, h)); after != before {
				t.Fatalf("已结束的运行不应再调度：%d → %d", before, after)
			}
		})
	}
	t.Run("canceled", func(t *testing.T) {
		h := newHarness(t)
		proj, v := designFixture(t, h)
		_, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
			map[string]any{"brdVersion": v}, RolePA)
		runID, _ := out["runId"].(string)
		if resp, out := h.do(t, http.MethodPost,
			"/api/projects/"+proj+"/design/runs/"+runID+"/cancel", nil, RolePA); resp.StatusCode != http.StatusOK {
			t.Fatalf("取消应成功：%d %v", resp.StatusCode, out)
		}
		before := len(designInstances(t, h))
		resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
			map[string]any{"brdVersion": v}, RolePA)
		if resp.StatusCode != http.StatusOK || out["started"] != false {
			t.Fatalf("已取消的运行应 200 started=false：%d %v", resp.StatusCode, out)
		}
		if after := len(designInstances(t, h)); after != before {
			t.Fatalf("已取消的运行不应再调度：%d → %d", before, after)
		}
	})
}

// 第二次续跑要换下一个号：重试序号来自账本里已有的失败次数，不是固定值。
func TestDesignResumeSecondAttemptUsesNextInstance(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	_, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	runID, _ := out["runId"].(string)
	blockDesignRun(t, h, proj, runID, "C")
	if resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v, "resumeFrom": "C"}, RolePA); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("第一次续跑应受理：%d %v", resp.StatusCode, out)
	}
	// 续跑实例又失败了：账本里再落一条 failed，第二次续跑的号码必须往后走。
	blockDesignRun(t, h, proj, runID, "C")
	if resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v, "resumeFrom": "C"}, RolePA); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("第二次续跑应受理：%d %v", resp.StatusCode, out)
	}
	instances := designInstances(t, h)
	if len(instances) != 3 {
		t.Fatalf("应调度三个实例（首次 + 两次续跑），实际 %v", instances)
	}
	if instances[1] == instances[2] {
		t.Fatalf("两次续跑必须用不同的实例号，实际都是 %s", instances[2])
	}
	if want := designRetryInstance(runID, 2); instances[2] != want {
		t.Fatalf("第二次续跑实例号应前进到 _retry_2：want %s got %s", want, instances[2])
	}
}

// 取消要终止「当前在跑的那个实例」：续跑过的运行不是首次的 runID。
func TestDesignCancelTerminatesCurrentInstance(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	_, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	runID, _ := out["runId"].(string)
	blockDesignRun(t, h, proj, runID, "C")
	if resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v, "resumeFrom": "C"}, RolePA); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("续跑应受理：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost,
		"/api/projects/"+proj+"/design/runs/"+runID+"/cancel", nil, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("取消应成功：%d %v", resp.StatusCode, out)
	}
	h.fake.mu.Lock()
	calls := append([]string(nil), h.fake.calls...)
	h.fake.mu.Unlock()
	want := designRetryInstance(runID, 1)
	terminated := false
	for _, c := range calls {
		if strings.Contains(c, "/terminate") && strings.Contains(c, want) {
			terminated = true
		}
	}
	if !terminated {
		t.Fatalf("取消应终止续跑实例 %s，实际调用 %v", want, calls)
	}
}

// 设计与单次 AI 草稿是两条路径：分阶段设计不落 artifact.drafted 版本，
// 单次草稿接口保持原样（历史功能不删）。
func TestDesignRunIsSeparateFromSingleShotDraft(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	unit := "unit-" + proj[len(proj)-4:]
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": unit, "name": "分阶段设计单元", "kind": "pbc", "proj": proj,
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("建单元失败：%d %v", resp.StatusCode, out)
	}
	aiDraftAccepted(t, h, unit, domain.PRD, "1.0.2", "# PRD\n\n## 1. 目标\n验收")
	if resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("应受理：%d %v", resp.StatusCode, out)
	}
	if n := aiDraftCount(t, h, unit, "ad"); n != 0 {
		t.Fatalf("分阶段设计受理不应落 AD 制品版本，实际 %d 条", n)
	}
	// 单次草稿路径仍在：请求能被受理（模型网关在夹具里可用）。
	resp, out := h.do(t, http.MethodPost, aiDraftPath(proj, unit, "ad"),
		map[string]string{"brdVersion": v}, RolePA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("单次 AI 草稿接口应保留：%d %v", resp.StatusCode, out)
	}
}

var _ = agentexec.ChatModel{}

// 项目隔离（PR !232 复核缺陷二）：读列表、读单次运行、读 diff 都按路径里的项目过滤。
//
// 旧实现 store 的 keep 和自己比，过滤从未生效：别的项目能读到这条运行。
// 三条入口都必须读不到，且 diff 不能因为「读得到 runID」就泄露它在别的项目里存在。
func TestDesignRunReadsAreProjectScoped(t *testing.T) {
	h := newHarness(t)
	proj, v := designFixture(t, h)
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": v}, RolePA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("应受理：%d %v", resp.StatusCode, out)
	}
	runID, _ := out["runId"].(string)
	if runID == "" {
		t.Fatal("回执缺 runId")
	}
	if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect",
		domain.ADDesignRun{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
			Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning}); err != nil {
		t.Fatal(err)
	}

	// 本项目读得到（对照组：否则下面三条 404 可能只是「什么都读不到」）。
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/design/runs", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("本项目读列表：%d %v", resp.StatusCode, out)
	}
	if runs, _ := out["runs"].([]any); len(runs) != 1 {
		t.Fatalf("本项目应读到这条运行：%v", out)
	}

	// 跨项目读列表：一条都没有。
	resp, out = h.do(t, http.MethodGet, "/api/projects/zzz/design/runs", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("跨项目读列表：%d %v", resp.StatusCode, out)
	}
	if runs, _ := out["runs"].([]any); len(runs) != 0 {
		t.Fatalf("别的项目不该读到这条运行：%v", out["runs"])
	}

	// 跨项目读单次运行：404。
	code, out := brdRawStatus(t, h, http.MethodGet, "/api/projects/zzz/design/runs/"+runID, nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("跨项目读单次运行应 404：%d %v", code, out)
	}

	// 跨项目读 diff：404（不能泄露 runID 在别的项目里存在）。
	code, out = brdRawStatus(t, h, http.MethodGet, "/api/projects/zzz/design/runs/"+runID+"/diff", nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("跨项目读 diff 应 404：%d %v", code, out)
	}
}
