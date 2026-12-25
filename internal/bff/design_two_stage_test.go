package bff

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestTwoStageADFlowEndToEndBFF(t *testing.T) {
	h := newHarness(t)
	h.bff.Pipe = &pipeline.Pipeline{Store: artifacts.New(t.TempDir())}
	proj := newBRDProject(t, h, "两段式 AD 端到端项目")
	h.bff.WorkerModel = (&aiDraftLLM{reply: `{"domains":[]}`}).start(t)

	// 1. BRD 未确认时：总览 canStart=false，且发起项目级设计必须被拒绝。
	draftVer := brdText(t, h, proj, "# 园区平台\n\n## 业务需求\n\n- 维护园区空间台账\n")
	resp, ov := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, ov)
	}
	if acts := ov["actions"].(map[string]any); acts["canStart"] != false {
		t.Fatalf("未确认 BRD 时总览 canStart 应为 false：%v", acts)
	}
	if brdMeta := ov["brd"].(map[string]any); brdMeta["confirmed"] != false {
		t.Fatalf("未确认 BRD 时 brd.confirmed 应为 false：%v", brdMeta)
	}
	code, rej := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": draftVer, "scope": "system"}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(rej["error"].(string), "确认 BRD") {
		t.Fatalf("未确认 BRD 发起设计必须被拦截：%d %v", code, rej)
	}

	// 2. 确认 BRD 后：默认发起走 mode="macro"；显式传 mode="full" 走兼容全量且运行号独立。
	confVer := aiDraftConfirmedBRD(t, h, proj, "# 园区平台\n\n## 业务需求\n\n- 维护园区空间台账\n- 调度设备巡检工单\n")
	resp, outMacro := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": confVer, "scope": "system"}, RolePA)
	if resp.StatusCode != http.StatusAccepted || outMacro["mode"] != domain.ADDesignModeMacro {
		t.Fatalf("默认项目级设计应走 macro 模式：%d %v", resp.StatusCode, outMacro)
	}
	macroRunID := outMacro["runId"].(string)

	resp, outFull := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"brdVersion": confVer, "scope": "system", "mode": domain.ADDesignModeFull}, RolePA)
	if resp.StatusCode != http.StatusAccepted || outFull["mode"] != domain.ADDesignModeFull {
		t.Fatalf("显式 mode=full 应兼容受理：%d %v", resp.StatusCode, outFull)
	}
	if outFull["runId"] == macroRunID {
		t.Fatalf("full 与 macro 模式运行号必须区分，实得同号 %s", macroRunID)
	}

	// 3. 写入宏观快照（仅 A+B，C–F 为空），校验总览渲染与绑定写入 macro_skeleton。
	macroDesign := domain.StampADSchemaVersion(domain.ADContract{
		Requirements: []domain.ADRequirement{{ID: "REQ-001", Title: "空间台账", Text: "维护园区空间"}},
		Actors:       []domain.ADActor{{ID: "ACT-001", Name: "运维人员"}},
		Domains:      []domain.ADDomain{{ID: "DOM-001", Name: "智慧园区"}},
		Subdomains:   []domain.ADSubdomain{{ID: "SUB-001", Name: "空间资产", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []domain.ADBoundedContext{
			{ID: "CTX-001", Name: "空间上下文", SubdomainID: "SUB-001"},
		},
		PBCs: []domain.ADPBC{
			{ID: "PBC-001", Name: "空间域", Responsibility: "管理园区与楼宇房间", Boundary: "不含计费", ContextID: "CTX-001"},
		},
		Concepts: []domain.ADConcept{
			{ID: "CON-001", Name: "空间节点", Color: domain.ADConceptPartyPlaceThing, DomainID: "DOM-001", ContextID: "CTX-001"},
		},
	})
	ctx := t.Context()
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
		domain.ADDesignStageFact{RunID: macroRunID, ProjectID: proj, Stage: "B", State: "finished", Design: &macroDesign}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect",
		domain.ADDesignRunResult{RunID: macroRunID, ProjectID: proj, State: domain.ADDesignStateDone, Stage: "B"}); err != nil {
		t.Fatal(err)
	}

	resp, bound := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": macroRunID, "pbcId": "PBC-001", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusCreated || bound["isMacroSkeleton"] != true || bound["stageScope"] != domain.ADStageScopeMacroSkeleton {
		t.Fatalf("绑定宏观快照应落 macro_skeleton：%d %v", resp.StatusCode, bound)
	}
	unitID := bound["unitId"].(string)

	// 宏观骨架在 ad-design 可读，且被确认/授权闸拦住、pbcDesign 标明缺 PRD。
	view := adDesignViewOf(t, h, unitID, RolePA)
	if view["stageScope"] != domain.ADStageScopeMacroSkeleton {
		t.Fatalf("ad-design 应回传 stageScope=macro_skeleton：%v", view["stageScope"])
	}
	pbcDesign := view["pbcDesign"].(map[string]any)
	if pbcDesign["isMacroSkeleton"] != true || pbcDesign["needsPrd"] != true || pbcDesign["canGenerate"] != false {
		t.Fatalf("缺 PRD 时 pbcDesign 应提示 needsPrd=true 且 canGenerate=false：%v", pbcDesign)
	}
	valGates := view["validation"].(map[string]any)["gates"].(map[string]any)
	if valGates["authorize"].(float64) < 1 {
		t.Fatalf("宏观骨架必须被授权闸阻断，避免误授权空壳：%v", valGates)
	}

	// 4. 阶段二：无 PRD 时默认拦截，allowSkipPrd=true 放行。
	code, rej = brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"scope": "pbc:" + unitID}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(rej["error"].(string), "PRD") {
		t.Fatalf("无 PRD 发起 pbc_detail 应默认拦截：%d %v", code, rej)
	}
	resp, skipOut := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"scope": "pbc:" + unitID, "allowSkipPrd": true}, RolePA)
	if resp.StatusCode != http.StatusAccepted || skipOut["mode"] != domain.ADDesignModePBCDetail {
		t.Fatalf("allowSkipPrd=true 应放行 pbc_detail：%d %v", resp.StatusCode, skipOut)
	}
	// 先把刚才的 skip 运行收口，避免干扰后续带 PRD 的完整发起。
	finishDesignRunAs(t, h, proj, skipOut["runId"].(string), domain.ADDesignStateDone)

	// 5. 为 PBC 写入 PRD 1.0.1、AT 1.0.1 及 HTML 原型，再发起 pbc_detail。
	if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 空间域 PRD v1\n支持园区/楼宇/房间三级台账",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "QA", domain.Version{
		T: domain.AT, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 空间域 AT v1\nGiven 已建园区 When 创建楼宇 Then 返回楼宇ID",
	}); err != nil {
		t.Fatal(err)
	}
	// 上传一个 HTML 原型文件验证原型摘要与版本接入。
	rec := uploadPrototypeFixture(t, h.srv.Config.Handler, "?pbc="+unitID, "space-page.html",
		[]byte(`<!doctype html><html><head><title>空间台账</title></head><body><h1>楼宇列表</h1><button>新建楼宇</button></body></html>`), RolePA)
	if rec.Code != http.StatusCreated {
		t.Fatalf("上传原型应成功：%d %s", rec.Code, rec.Body.String())
	}

	resp, pbcOut := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"scope": "pbc:" + unitID}, RolePA)
	if resp.StatusCode != http.StatusAccepted || pbcOut["mode"] != domain.ADDesignModePBCDetail {
		t.Fatalf("具备 PRD+AT+原型时应受理 pbc_detail：%d %v", resp.StatusCode, pbcOut)
	}
	sv := pbcOut["sourceVersions"].(map[string]any)
	if sv["prd"] != "1.0.1" || sv["at"] != "1.0.1" || sv["macroRunId"] != macroRunID {
		t.Fatalf("sourceVersions 应完整记录上游版本：%v", sv)
	}

	// 6. 写入阶段二详细 AD 草稿（记录当前原型版本/摘要），验证仅上传新版原型也能触发 upstreamDrift.protoStale=true。
	protoV1, _ := sv["proto"].(string)
	protoD1, _ := sv["protoDigest"].(string)
	if protoV1 == "" || protoD1 == "" {
		t.Fatalf("上传 HTML 原型后 sourceVersions 应记录 proto 与 protoDigest：%v", sv)
	}
	detailAD := macroDesign
	detailAD.StageScope = domain.ADStageScopePBCDetail
	detailAD.SourceVersions = &domain.ADSourceVersions{
		BRD: confVer, BRDDigest: domain.ADBRDDigest("# 园区平台\n\n## 业务需求\n\n- 维护园区空间台账\n- 调度设备巡检工单\n"),
		MacroRunID: macroRunID, MacroAD: macroRunID,
		PRD: "1.0.1", PRDDigest: domain.ADBRDDigest("# 空间域 PRD v1\n支持园区/楼宇/房间三级台账"),
		AT: "1.0.1", ATDigest: domain.ADBRDDigest("# 空间域 AT v1\nGiven 已建园区 When 创建楼宇 Then 返回楼宇ID"),
		Proto: protoV1, ProtoDigest: protoD1,
	}
	detailAD.Aggregates = []domain.ADAggregate{{
		ID: "AGG-001", Name: "空间节点", Root: "空间节点", PBCID: "PBC-001",
		Entities: []domain.ADAggregateEntity{{ID: "ENT-001", Name: "空间节点"}},
	}}
	if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.2", St: domain.StDraft, Source: domain.SourceManual,
		DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.AT, V: "1.0.1"}},
		Structured: &detailAD,
	}); err != nil {
		t.Fatal(err)
	}
	// 先仅上传一版新 HTML 原型，验证原型更新立即触发 upstreamDrift.protoStale=true。
	rec2 := uploadPrototypeFixture(t, h.srv.Config.Handler, "?pbc="+unitID, "space-page-v2.html",
		[]byte(`<!doctype html><html><head><title>空间台账 v2</title></head><body><h1>楼宇与租户</h1><select aria-label="出租状态"><option>已租</option><option>空置</option></select><button>批量调价</button></body></html>`), RolePA)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("上传新版原型应成功：%d %s", rec2.Code, rec2.Body.String())
	}
	viewProtoDrift := adDesignViewOf(t, h, unitID, RolePA)
	pDrift := viewProtoDrift["upstreamDrift"].(map[string]any)
	if pDrift["stale"] != true || pDrift["protoStale"] != true {
		t.Fatalf("原型更新后必须检出 upstreamDrift.protoStale=true：%v", pDrift)
	}
	// 再升级 PRD 到 1.0.2，验证 PRD 与原型漂移同时被检出。
	if _, err := h.st.Append(ctx, unitID, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.2", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 空间域 PRD v2\n新增房间租金面积字段与禁用校验",
	}); err != nil {
		t.Fatal(err)
	}

	viewAfter := adDesignViewOf(t, h, unitID, RolePA)
	drift := viewAfter["upstreamDrift"].(map[string]any)
	if drift["stale"] != true || drift["prdStale"] != true || drift["protoStale"] != true {
		t.Fatalf("PRD 与原型升级后 ad-design 必须同时检出 prdStale 与 protoStale：%v", drift)
	}
	// /api/state 也应同步下发 upstreamDrift 与 pbcDesign。
	resp, stOut := h.do(t, http.MethodGet, "/api/state?pbc="+unitID, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/state 失败：%d %v", resp.StatusCode, stOut)
	}
	if stDrift, _ := stOut["upstreamDrift"].(map[string]any); stDrift == nil || stDrift["stale"] != true || stDrift["protoStale"] != true {
		t.Fatalf("/api/state 应返回 upstreamDrift.stale=true 与 protoStale=true：%v", stOut["upstreamDrift"])
	}
	// 再次发起 pbc_detail 应因 PRD/原型更新自动拿到新 runId 并受理（不撞旧运行）。
	resp, pbcOut2 := h.do(t, http.MethodPost, "/api/projects/"+proj+"/design/runs",
		map[string]any{"scope": "pbc:" + unitID}, RolePA)
	if resp.StatusCode != http.StatusAccepted || pbcOut2["runId"] == pbcOut["runId"] {
		t.Fatalf("PRD/原型更新后重算详细 AD 应分配新 runId 并受理：%d %v", resp.StatusCode, pbcOut2)
	}
}
