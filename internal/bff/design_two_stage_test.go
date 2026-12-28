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

	// 3. 写入宏观快照（仅 A+B，C–F 为空），校验绑定只建立绑定关系而不写入 AD 1.0.1 骨架草稿。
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
	if resp.StatusCode != http.StatusCreated || bound["macroBound"] != true || bound["adVersion"] != "" || bound["isMacroSkeleton"] != false || bound["stageScope"] != "" {
		t.Fatalf("宏观快照绑定应只建单元并落绑定事实、不写 AD 1.0.1 草稿：%d %v", resp.StatusCode, bound)
	}
	unitID := bound["unitId"].(string)

	// 重复绑定无 AD 单元仍应幂等返回 200 alreadyBound=true 且不新增 AD 版本。
	resp, again := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": macroRunID, "pbcId": "PBC-001", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusOK || again["alreadyBound"] != true || again["macroBound"] != true || again["unitId"] != unitID || again["adVersion"] != "" {
		t.Fatalf("重复绑定无 AD 宏观单元应幂等返回 200：%d %v", resp.StatusCode, again)
	}

	// 绑定后单元尚无 AD 版本：ad-design 返回 404，/api/state 下发完整 pbcDesign（含宏观边界上下文）且无未提交 AD 草稿。
	adCode, _ := brdRawStatus(t, h, http.MethodGet, "/api/artifacts/ad-design?pbc="+unitID, nil, RolePA)
	if adCode != http.StatusNotFound {
		t.Fatalf("宏观绑定不写 AD 草稿，ad-design 应返回 404，实得 %d", adCode)
	}
	resp, stInit := h.do(t, http.MethodGet, "/api/state?pbc="+unitID, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/state 失败：%d %v", resp.StatusCode, stInit)
	}
	versMap, _ := stInit["versions"].(map[string]any)
	if adVers, _ := versMap["ad"].([]any); len(adVers) != 0 {
		t.Fatalf("宏观绑定后单元不应存在 AD 草稿版本：%v", adVers)
	}
	pbcDesign := stInit["pbcDesign"].(map[string]any)
	if pbcDesign["macroBound"] != true || pbcDesign["macroRunId"] != macroRunID ||
		pbcDesign["pbcId"] != "PBC-001" || pbcDesign["pbcResponsibility"] != "管理园区与楼宇房间" ||
		pbcDesign["pbcBoundary"] != "不含计费" || pbcDesign["needsPrd"] != true || pbcDesign["canGenerate"] != false {
		t.Fatalf("宏观绑定无 AD 时 /api/state 的 pbcDesign 应完整返回宏观边界与缺 PRD 状态：%v", pbcDesign)
	}
	if ctxs, _ := pbcDesign["contextNames"].([]any); len(ctxs) != 1 || ctxs[0] != "空间上下文" {
		t.Fatalf("pbcDesign 应返回限界上下文标签：%v", pbcDesign["contextNames"])
	}
	// 总览应 0 阻断、无 1.0.1 草稿噪音，且卡片已回填 unitId。
	resp, ovAfterBind := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("绑定后 overview 失败：%d %v", resp.StatusCode, ovAfterBind)
	}
	ovBody := ovAfterBind["overview"].(map[string]any)
	if sum := ovBody["summary"].(map[string]any); sum["blocking"].(float64) != 0 {
		t.Fatalf("宏观绑定无 AD 草稿后总览应为 0 阻断：%v", sum)
	}
	if pbcs := ovBody["pbcs"].([]any); len(pbcs) != 1 || pbcs[0].(map[string]any)["unit"] != unitID || pbcs[0].(map[string]any)["source"] != domain.ADProjectSourceDesignDraft {
		t.Fatalf("宏观绑定后总览卡片应复用宏观快照并回填 unitId：%v", pbcs)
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
		T: domain.AD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual,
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

func TestTwoStageADLegacyMacroSkeletonDenoiseCustomNameAndMixedOverview(t *testing.T) {
	h := newHarness(t)
	proj := newBRDProject(t, h, "两段式向后兼容与混排项目")
	confVer := aiDraftConfirmedBRD(t, h, proj, "# 园区平台\n\n## 业务需求\n\n- 接入设备\n- 管理空间\n- 调度工单\n")

	macroRunID := "adrun-macro-compat"
	macroDesign := domain.StampADSchemaVersion(domain.ADContract{
		Requirements: []domain.ADRequirement{
			{ID: "REQ-001", Title: "设备接入", Text: "接入设备"},
			{ID: "REQ-002", Title: "空间管理", Text: "管理空间"},
			{ID: "REQ-003", Title: "工单调度", Text: "调度工单"},
		},
		Actors:     []domain.ADActor{{ID: "ACT-001", Name: "运维员"}},
		Domains:    []domain.ADDomain{{ID: "DOM-001", Name: "智慧园区"}},
		Subdomains: []domain.ADSubdomain{{ID: "SUB-001", Name: "运营", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []domain.ADBoundedContext{
			{ID: "CTX-001", Name: "物联上下文", SubdomainID: "SUB-001"},
			{ID: "CTX-002", Name: "空间上下文", SubdomainID: "SUB-001"},
			{ID: "CTX-003", Name: "工单上下文", SubdomainID: "SUB-001"},
		},
		PBCs: []domain.ADPBC{
			{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备接入与协议解析", ContextID: "CTX-001"},
			{ID: "PBC-002", Name: "空间管理域", Responsibility: "园区楼宇与房间台账", ContextID: "CTX-002"},
			{ID: "PBC-003", Name: "工单运营域", Responsibility: "巡检与报修工单调度", ContextID: "CTX-003"},
		},
		Concepts: []domain.ADConcept{
			{ID: "CON-001", Name: "设备网关", Color: domain.ADConceptPartyPlaceThing, DomainID: "DOM-001", ContextID: "CTX-001"},
			{ID: "CON-002", Name: "楼宇空间", Color: domain.ADConceptPartyPlaceThing, DomainID: "DOM-001", ContextID: "CTX-002"},
		},
	})
	ctx := t.Context()
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect", domain.ADDesignRun{
		RunID: macroRunID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, Mode: domain.ADDesignModeMacro,
		BRDVersion: confVer, BRDDigest: domain.ADBRDDigest("# 园区平台"), Stage: "A", State: domain.ADDesignStateRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
		domain.ADDesignStageFact{RunID: macroRunID, ProjectID: proj, Stage: "B", State: "finished", Design: &macroDesign}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect",
		domain.ADDesignRunResult{RunID: macroRunID, ProjectID: proj, State: domain.ADDesignStateDone, Stage: "B"}); err != nil {
		t.Fatal(err)
	}

	// 1. 模拟测试环境存量老数据：PBC-001 历史上已落过一份 macro_skeleton 的 AD 1.0.1。
	createProjectUnit(t, h, proj, "u-legacy-iot", "物联接入域")
	legacyScoped, _ := domain.ScopeADContractToPBC(macroDesign, "PBC-001")
	legacyScoped.StageScope = domain.ADStageScopeMacroSkeleton
	legacyScoped.ExtractedFrom = "design-run:" + macroRunID + "/PBC-001"
	legacyScoped.SourceVersions = &domain.ADSourceVersions{BRD: confVer, MacroRunID: macroRunID, MacroAD: macroRunID}
	legacyScoped = domain.StampADSchemaVersion(legacyScoped)
	if _, err := h.st.Append(ctx, "u-legacy-iot", store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, Structured: &legacyScoped,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignPBCBound, "PA", store.ADDesignBinding{
		ProjectID: proj, RunID: macroRunID, PBCID: "PBC-001", PBCName: "物联接入域",
		UnitID: "u-legacy-iot", UnitName: "物联接入域", ADVersion: "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}

	// 存量 macro_skeleton 在单元级 ad-design 仍被授权闸阻断，严防误授权空壳。
	legacyView := adDesignViewOf(t, h, "u-legacy-iot", RolePA)
	if gates := legacyView["validation"].(map[string]any)["gates"].(map[string]any); gates["authorize"].(float64) < 1 {
		t.Fatalf("存量 macro_skeleton 必须继续被授权闸拦截：%v", gates)
	}

	// 2. 新绑定 PBC-002 并指定自定义单元名（与 PBC 名称不同），校验绑定关系仍准确回填 Unit/UnitName。
	resp, b2 := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": macroRunID, "pbcId": "PBC-002", "unitName": "自定义空间交付单元", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusCreated || b2["macroBound"] != true || b2["adVersion"] != "" {
		t.Fatalf("自定义名称宏观绑定应成功且不写 AD：%d %v", resp.StatusCode, b2)
	}
	unit2 := b2["unitId"].(string)

	// 此时项目级总览：老数据 macro_skeleton 自动去噪（0 阻断、无 draft/1.0.1 噪音），PBC-001/PBC-002 均准确回填 unit，PBC-003 仍未绑定。
	resp, ov1 := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview 失败：%d %v", resp.StatusCode, ov1)
	}
	ovData1 := ov1["overview"].(map[string]any)
	if sum := ovData1["summary"].(map[string]any); sum["blocking"].(float64) != 0 {
		t.Fatalf("存在宏观快照时存量 macro_skeleton 应自动去噪实现 0 阻断：%v", sum)
	}
	pbcByID := map[string]map[string]any{}
	for _, raw := range ovData1["pbcs"].([]any) {
		m := raw.(map[string]any)
		pbcByID[m["id"].(string)] = m
	}
	if pbcByID["PBC-001"]["unit"] != "u-legacy-iot" || pbcByID["PBC-001"]["source"] != domain.ADProjectSourceDesignDraft {
		t.Fatalf("存量 macro_skeleton 应回落宏观快照并保留 unit：%v", pbcByID["PBC-001"])
	}
	if pbcByID["PBC-002"]["unit"] != unit2 || pbcByID["PBC-002"]["unitName"] != "自定义空间交付单元" {
		t.Fatalf("自定义 unitName 绑定必须通过 bindings 回填到总览卡片：%v", pbcByID["PBC-002"])
	}
	if pbcByID["PBC-003"]["unit"] != "" && pbcByID["PBC-003"]["unit"] != nil {
		t.Fatalf("未绑定 PBC-003 不应带 unit：%v", pbcByID["PBC-003"])
	}

	// 3. 混排场景：为自定义名称的 unit2 写入首版真实详细 AD 1.0.1（pbc_detail），
	//    同时再绑定 PBC-003（无 AD）。验证总览正确混排：PBC-002 走真实单元草稿 1.0.1，PBC-001/PBC-003 走宏观快照且均保留各自 unit。
	resp, b3 := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": macroRunID, "pbcId": "PBC-003", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("绑定 PBC-003 失败：%d %v", resp.StatusCode, b3)
	}
	unit3 := b3["unitId"].(string)

	detail2, _ := domain.ScopeADContractToPBC(macroDesign, "PBC-002")
	detail2.StageScope = domain.ADStageScopePBCDetail
	detail2.SourceVersions = &domain.ADSourceVersions{BRD: confVer, MacroRunID: macroRunID, MacroAD: macroRunID, PRD: "1.0.1"}
	detail2.Aggregates = []domain.ADAggregate{{
		ID: "AGG-SP-1", Name: "楼宇空间", Root: "楼宇空间", PBCID: "PBC-002",
		Entities: []domain.ADAggregateEntity{{ID: "ENT-SP-1", Name: "楼宇空间"}},
	}}
	detail2.Components = []domain.ADComponent{{ID: "CMP-SP-1", Name: "空间服务", OwnerPBCID: "PBC-002", Responsibility: "管理空间"}}
	detail2 = domain.StampADSchemaVersion(detail2)
	if _, err := h.st.Append(ctx, unit2, store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, Structured: &detail2,
	}); err != nil {
		t.Fatal(err)
	}

	resp, ov2 := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("混排 overview 失败：%d %v", resp.StatusCode, ov2)
	}
	if cands, _ := ov2["candidates"].([]any); len(cands) != 0 {
		t.Fatalf("3/3 绑定完成后候选列表应清空：%v", cands)
	}
	pbcByID2 := map[string]map[string]any{}
	for _, raw := range ov2["overview"].(map[string]any)["pbcs"].([]any) {
		m := raw.(map[string]any)
		pbcByID2[m["id"].(string)] = m
	}
	if len(pbcByID2) != 3 {
		t.Fatalf("混排后总览应保留全部 3 个 PBC：%v", pbcByID2)
	}
	if pbcByID2["PBC-002"]["source"] != domain.ADProjectSourceDraft || pbcByID2["PBC-002"]["version"] != "1.0.1" || pbcByID2["PBC-002"]["unit"] != unit2 {
		t.Fatalf("已完成详细 AD 的 PBC-002 应展示真实单元 AD 1.0.1：%v", pbcByID2["PBC-002"])
	}
	if pbcByID2["PBC-001"]["source"] != domain.ADProjectSourceDesignDraft || pbcByID2["PBC-001"]["unit"] != "u-legacy-iot" {
		t.Fatalf("存量骨架 PBC-001 应继续由宏观快照承载并带 unit：%v", pbcByID2["PBC-001"])
	}
	if pbcByID2["PBC-003"]["source"] != domain.ADProjectSourceDesignDraft || pbcByID2["PBC-003"]["unit"] != unit3 {
		t.Fatalf("仅绑定无 AD 的 PBC-003 应由宏观快照承载并带 unit：%v", pbcByID2["PBC-003"])
	}
}
