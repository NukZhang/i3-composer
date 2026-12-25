package bff

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 分阶段设计运行可见性、恢复入口与候选 PBC 预览/绑定（Gitee #IL4IIE）。

func overviewSnapshotDesign() domain.ADContract {
	return domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "提交申请", Text: "客户提交申请"}},
		Actors:        []domain.ADActor{{ID: "ACT-001", Name: "客户"}},
		Scenarios:     []domain.ADScenario{{ID: "SCN-001", Name: "提交", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		PBCs: []domain.ADPBC{
			{ID: "PBC-001", Name: "受理", Responsibility: "受理申请", ContextID: "CTX-001"},
			{ID: "PBC-002", Name: "结算", Responsibility: "负责结算", ContextID: "CTX-001"},
		},
		Components: []domain.ADComponent{
			{ID: "CMP-001", Name: "受理服务", Type: "service", Responsibility: "受理", OwnerPBCID: "PBC-001"},
			{ID: "CMP-002", Name: "结算服务", Type: "service", Responsibility: "结算", OwnerPBCID: "PBC-002"},
		},
		Aggregates: []domain.ADAggregate{
			{ID: "AGG-001", Name: "申请", Root: "申请", PBCID: "PBC-001", ContextID: "CTX-001",
				Entities:     []domain.ADAggregateEntity{{ID: "ENT-001", Name: "申请"}},
				DomainEvents: []domain.ADDomainEvent{{ID: "DEV-001", Name: "申请已提交", Topic: "apply.submitted"}}},
			{ID: "AGG-002", Name: "账单", Root: "账单", PBCID: "PBC-002", ContextID: "CTX-001",
				Entities: []domain.ADAggregateEntity{{ID: "ENT-002", Name: "账单"}}},
		},
		Tables: []domain.ADTable{
			{ID: "TBL-001", Name: "apply", AggregateID: "AGG-001", PBCID: "PBC-001",
				Columns: []domain.ADColumn{{ID: "COL-001", Name: "id", Type: "bigint", PrimaryKey: true}}},
			{ID: "TBL-002", Name: "bill", AggregateID: "AGG-002", PBCID: "PBC-002",
				Columns: []domain.ADColumn{{ID: "COL-002", Name: "id", Type: "bigint", PrimaryKey: true}}},
		},
		Datastores: []domain.ADDatastore{{ID: "DST-001", Name: "受理库", Kind: "postgres", OwnerPBCID: "PBC-001"}},
		Middleware: []domain.ADMiddleware{{ID: "MW-001", Name: "事件总线", Kind: "kafka", OwnerPBCID: "PBC-001"}},
		APIs: []domain.ADAPI{
			{ID: "API-001", Name: "提交申请", Method: "POST", Path: "/apply", Direction: "north_south",
				ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Request: "id", Response: "status",
				Consumers: []string{"ACT-001", "PBC-002"}},
			{ID: "API-002", Name: "发起结算", Method: "POST", Path: "/settle", Direction: "east_west",
				ProviderPBCID: "PBC-002", ProviderComponentID: "CMP-002", Request: "bill", Response: "ok",
				Consumers: []string{"PBC-001"}},
		},
		APISpecs: []domain.ADAPISpec{
			{ID: "ASPC-001", APIID: "POST /apply", Direction: "north_south", OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"PBC-002"}},
			{ID: "ASPC-002", APIID: "POST /settle", Direction: "east_west", OwnerPBCID: "PBC-002", OwnerComponentID: "CMP-002", ConsumerPBCIDs: []string{"PBC-001"}},
		},
		Events: []domain.ADEvent{
			{ID: "EVT-001", Name: "申请已提交", Topic: "apply.submitted", Direction: "pub", Payload: "id",
				ProducerPBCID: "PBC-001", ProducerComponentID: "CMP-001", Consumers: []string{"PBC-002"}},
			{ID: "EVT-002", Name: "账单已支付", Topic: "bill.paid", Direction: "pub", Payload: "id",
				ProducerPBCID: "PBC-002", ProducerComponentID: "CMP-002"},
		},
		EventSpecs: []domain.ADEventSpec{
			{ID: "ESPC-001", Topic: "apply.submitted", Direction: "pub", ProducerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"PBC-002"}},
			{ID: "ESPC-002", Topic: "bill.paid", Direction: "pub", ProducerPBCID: "PBC-002", OwnerComponentID: "CMP-002"},
		},
		PBCSequences: []domain.ADPBCSequence{
			{ID: "PSEQ-001", Name: "受理域内", PBCID: "PBC-001", ScenarioID: "SCN-001",
				Messages: []domain.ADSequenceMessage{{ID: "MSG-001", From: "CMP-001", To: "DST-001", Kind: "sync", Ref: "POST /apply"}}},
		},
	}
}

func seedOverviewDoneRun(t *testing.T, h *harness, proj, runID, brdVer, brdText string, design domain.ADContract) {
	t.Helper()
	ctx := t.Context()
	if err := h.st.Ensure(ctx, store.ADDesignLedger); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect",
		domain.ADDesignRun{
			RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
			BRDVersion: brdVer, BRDDigest: domain.ADBRDDigest(brdText),
			SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
			AgentID: "x-architect", Model: "stub-model",
			Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning, At: "12-20 10:00",
		}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
		domain.ADDesignStageFact{
			RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageF, State: "finished",
			At: "12-20 10:05", Design: &design, Model: "stub-model", Tokens: 120,
		}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect",
		domain.ADDesignRunResult{
			RunID: runID, ProjectID: proj, State: domain.ADDesignStateDone,
			Stage: domain.ADDesignStageF, At: "12-20 10:05",
		}); err != nil {
		t.Fatal(err)
	}
}

func seedOverviewBlockedRun(t *testing.T, h *harness, proj, runID, brdVer, brdText string) {
	t.Helper()
	ctx := t.Context()
	if err := h.st.Ensure(ctx, store.ADDesignLedger); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect",
		domain.ADDesignRun{
			RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
			BRDVersion: brdVer, BRDDigest: domain.ADBRDDigest(brdText),
			SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
			AgentID: "x-architect", Model: "stub-model",
			Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning, At: "12-20 10:00",
		}); err != nil {
		t.Fatal(err)
	}
	partial := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "提交", Text: "客户提交申请"}},
		Actors:        []domain.ADActor{{ID: "ACT-001", Name: "客户"}},
		Scenarios:     []domain.ADScenario{{ID: "SCN-001", Name: "提交", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
		domain.ADDesignStageFact{RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageA, State: "finished", At: "12-20 10:00", Design: &partial}); err != nil {
		t.Fatal(err)
	}
	issues := []domain.DesignIssue{{
		Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: domain.ADSeverityBlock,
		Text: "阶段 B 调用模型失败：上游响应 HTTP 524；Authorization: Bearer top-secret-key api_key=sk-abcdef1234567890",
		Hint: "模型网关可用后从本阶段重试；已完成的阶段产物不受影响",
	}}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFailed, "x-architect",
		domain.ADDesignStageFact{
			RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageB, State: "failed",
			At: "12-20 10:01", Detail: "调用模型失败", Issues: issues, Design: &partial,
		}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect",
		domain.ADDesignRunResult{
			RunID: runID, ProjectID: proj, State: domain.ADDesignStateBlocked,
			Stage: domain.ADDesignStageB, At: "12-20 10:01", Detail: "调用模型失败", Issues: issues,
		}); err != nil {
		t.Fatal(err)
	}
}

func TestADOverviewNotStartedAndBlockedRunVisible(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "设计运行状态项目")
	brdText := "# 需求\n\n## 业务需求\n\n- 客户提交申请\n"
	ver := aiDraftConfirmedBRD(t, h, proj, brdText)
	h.bff.WorkerModel = (&aiDraftLLM{reply: "{}"}).start(t)

	// 未开始：available=false 但 designRun 明确写未开始与发起入口。
	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, out)
	}
	ov := out["overview"].(map[string]any)
	if ov["available"] != false {
		t.Fatalf("没有单元/快照时应保持 available=false：%v", ov)
	}
	dr := out["designRun"].(map[string]any)
	if dr["status"] != "not_started" || dr["statusText"] != "未开始" {
		t.Fatalf("未开始状态应可区分：%v", dr)
	}
	acts := out["actions"].(map[string]any)
	if acts["canStart"] != true || acts["canResume"] != false || acts["startBrdVersion"] != ver {
		t.Fatalf("有权限且有模型时应提供发起入口：%v", acts)
	}

	// 阻塞：阶段 B、错误摘要脱敏、可续跑且阶段为 B。
	runID := designRunID(proj, ver, "system")
	seedOverviewBlockedRun(t, h, proj, runID, ver, brdText)
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, out)
	}
	dr = out["designRun"].(map[string]any)
	if dr["status"] != "blocked" || dr["stage"] != "B" || dr["statusText"] != "阻塞" {
		t.Fatalf("阻塞状态应显示阶段 B：%v", dr)
	}
	if dr["brdVersion"] != ver {
		t.Fatalf("应显示关联 BRD 版本：%v", dr)
	}
	errSum, _ := dr["errorSummary"].(string)
	if !strings.Contains(errSum, "DESIGN_MODEL_FAILED") || !strings.Contains(errSum, "HTTP 524") {
		t.Fatalf("错误摘要应包含模型失败与 HTTP 524：%q", errSum)
	}
	if strings.Contains(errSum, "top-secret-key") || strings.Contains(errSum, "sk-abcdef1234567890") {
		t.Fatalf("错误摘要不得暴露密钥/令牌：%q", errSum)
	}
	if sugg, _ := dr["suggestion"].(string); !strings.Contains(sugg, "从阶段 B 继续") {
		t.Fatalf("阻塞建议应说明从阶段 B 继续：%q", sugg)
	}
	stages, _ := dr["stages"].([]any)
	if len(stages) != 2 {
		t.Fatalf("运行详情应列出 A 与 B 阶段：%v", stages)
	}
	acts = out["actions"].(map[string]any)
	if acts["canResume"] != true || acts["resumeStage"] != "B" || acts["canStart"] != false {
		t.Fatalf("阻塞时应按服务端结论提供从 B 继续：%v", acts)
	}

	// BRD 变更（新版本未确认）：提示重新校验，禁止直接续跑旧运行，且在未确认新 BRD 前禁止直接发起。
	brdText2(t, h, proj, "# 需求\n\n## 业务需求\n\n- 客户提交申请并上传材料\n")
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, out)
	}
	dr = out["designRun"].(map[string]any)
	if dr["brdChanged"] != true || !strings.Contains(dr["brdChangeText"].(string), "重新校验") {
		t.Fatalf("BRD 变更应提示重新校验：%v", dr)
	}
	acts = out["actions"].(map[string]any)
	if acts["canResume"] != false || acts["canStart"] != false {
		t.Fatalf("新 BRD 未确认前应禁止续跑旧运行且禁止直接发起：%v", acts)
	}
	// 确认新版本 BRD 后，允许按新版本发起。
	aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 业务需求\n\n- 客户提交申请并上传材料\n")
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview after confirm：%d %v", resp.StatusCode, out)
	}
	acts = out["actions"].(map[string]any)
	if acts["canResume"] != false || acts["canStart"] != true {
		t.Fatalf("新 BRD 确认后应禁止续跑旧运行、允许按新版本发起：%v", acts)
	}
	if _, ok := out["runs"].([]any); !ok {
		t.Fatalf("response 应提供 runs 摘要：%v", out)
	}
}

// brdText2 保存新 BRD 版本（不确认也可用于触发换版提示）。
func brdText2(t *testing.T, h *harness, proj, text string) string {
	t.Helper()
	return brdText(t, h, proj, text)
}

func TestADOverviewCandidatePreviewAndExplicitBind(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "候选 PBC 绑定项目")
	brd := "# 需求\n\n## 业务需求\n\n- 客户提交申请\n"
	ver := aiDraftConfirmedBRD(t, h, proj, brd)
	runID := "adrun-bind-done"
	seedOverviewDoneRun(t, h, proj, runID, ver, brd, overviewSnapshotDesign())

	// 完成快照且尚无 unit：总览可用、候选可预览/可显式绑定，但不自动建单元。
	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, out)
	}
	dr := out["designRun"].(map[string]any)
	if dr["status"] != "done" || dr["designAvailable"] != true {
		t.Fatalf("应显示完成状态与快照可用：%v", dr)
	}
	cands, _ := out["candidates"].([]any)
	if len(cands) != 2 {
		t.Fatalf("完成快照应列出 2 个候选 PBC：%v", cands)
	}
	for _, raw := range cands {
		c := raw.(map[string]any)
		if c["readOnly"] != true || c["canPreview"] != true || c["canBind"] != true || c["bound"] != false {
			t.Fatalf("未绑定候选应只读可预览且可绑定：%v", c)
		}
	}
	uv, _ := h.bff.loadUnits(t.Context())
	if len(uv.Units) != 0 {
		t.Fatalf("总览读取不能自动建单元：%+v", uv.Units)
	}

	// 只读预览：来源 design_draft、readOnly=true、动作不可写。
	resp, cand := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview/candidate?pbc=PBC-001&runId="+runID, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("候选预览：%d %v", resp.StatusCode, cand)
	}
	if cand["readOnly"] != true || cand["source"] != domain.ADProjectSourceDesignDraft || cand["candidate"] != true {
		t.Fatalf("候选预览应标只读设计草案：%v", cand)
	}
	groups, _ := cand["pbcGroups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("候选预览应只含该 PBC 分组：%v", groups)
	}
	if cand["actions"].(map[string]any)["canEdit"] != false {
		t.Fatalf("候选预览不可编辑：%v", cand["actions"])
	}

	// 绑定必须显式确认；未签名会话不能绑定。
	code, msg := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"pbcId": "PBC-001"}, RolePA)
	if code != http.StatusBadRequest || !strings.Contains(msg["error"].(string), "confirm") {
		t.Fatalf("缺少显式确认应拒绝：%d %v", code, msg)
	}
	code, _ = brdRawStatus(t, h, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"pbcId": "PBC-001", "confirm": true}, "")
	if code != http.StatusForbidden {
		t.Fatalf("未签名会话绑定应 403：%d", code)
	}

	// 显式确认绑定：生成 PBC 单元并写入该结构草稿，不自动确认、不自动授权。
	resp, bound := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": runID, "pbcId": "PBC-001", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("绑定应 201：%d %v", resp.StatusCode, bound)
	}
	unitID, _ := bound["unitId"].(string)
	if unitID == "" || bound["adVersion"] != "1.0.1" || bound["confirmed"] != false || bound["authorized"] != false {
		t.Fatalf("绑定回执不完整：%v", bound)
	}
	if bound["source"] != domain.ADProjectSourceDesignDraft {
		t.Fatalf("绑定来源应标设计草案：%v", bound)
	}
	uv, _ = h.bff.loadUnits(t.Context())
	if len(uv.Units) != 1 || uv.Units[0].ID != unitID || uv.Units[0].Proj != proj || uv.Units[0].Kind != "pbc" {
		t.Fatalf("应生成真实 PBC 交付单元：%+v", uv.Units)
	}
	// 绑定后 unit 的 AD 设计视图：来源草稿、可编辑、未确认、未授权、追溯来源保留。
	view := adDesignViewOf(t, h, unitID, RolePA)
	if view["source"] != domain.ADDesignSourceDraft || view["confirmed"] != false {
		t.Fatalf("绑定后应为未确认草稿：%v", view["source"])
	}
	if view["actions"].(map[string]any)["canEdit"] != true {
		t.Fatalf("绑定后应可编辑：%v", view["actions"])
	}
	if view["authorization"].(map[string]any)["authorized"] == true {
		t.Fatalf("绑定不能自动授权：%v", view["authorization"])
	}
	designObj := view["design"].(map[string]any)
	if designObj["extractedFrom"] != "design-run:"+runID+"/PBC-001" {
		t.Fatalf("草稿应保留追溯来源：%v", designObj["extractedFrom"])
	}
	if len(view["pbcGroups"].([]any)) != 1 {
		t.Fatalf("绑定草稿只应包含该 PBC：%v", view["pbcGroups"])
	}
	// 账本上没有授权事实。
	facts, err := h.st.Load(t.Context(), unitID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Type == store.FactADAuthorizationGranted {
			t.Fatalf("绑定不得落授权事实：%+v", f)
		}
	}
	// 幂等：同运行同 PBC 再绑定返回 alreadyBound 且不新增版本/单元。
	resp, again := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": runID, "pbcId": "PBC-001", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusOK || again["alreadyBound"] != true || again["unitId"] != unitID {
		t.Fatalf("重复绑定应幂等回执：%d %v", resp.StatusCode, again)
	}
	factsUnit, err := h.st.Load(t.Context(), unitID)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(unitID, factsUnit)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Versions[domain.AD]) != 1 {
		t.Fatalf("重复绑定不应新增 AD 版本：%d", len(v.Versions[domain.AD]))
	}
	uv, _ = h.bff.loadUnits(t.Context())
	if len(uv.Units) != 1 {
		t.Fatalf("重复绑定不应新增单元：%+v", uv.Units)
	}

	// 只绑定第一个候选 PBC 后再读总览：其余未绑定候选仍必须可见且可继续绑定，
	// 总览卡片与跨 PBC 依赖/事件流不能因绑定第一个单元而瞬间丢失（#IL53N2）。
	resp, mid := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("部分绑定后 overview：%d %v", resp.StatusCode, mid)
	}
	midCands, _ := mid["candidates"].([]any)
	if len(midCands) != 2 {
		t.Fatalf("绑定 1/2 后仍应列出 2 个候选（1 已绑定 + 1 待绑定）：%v", midCands)
	}
	var seenBound1, seenOpen2 bool
	for _, raw := range midCands {
		mc := raw.(map[string]any)
		if mc["pbcId"] == "PBC-001" && mc["bound"] == true && mc["canBind"] == false {
			seenBound1 = true
		}
		if mc["pbcId"] == "PBC-002" && mc["bound"] == false && mc["canBind"] == true {
			seenOpen2 = true
		}
	}
	if !seenBound1 || !seenOpen2 {
		t.Fatalf("部分绑定后候选状态不对：bound1=%v open2=%v %v", seenBound1, seenOpen2, midCands)
	}
	midOV := mid["overview"].(map[string]any)
	if len(midOV["pbcs"].([]any)) != 2 {
		t.Fatalf("部分绑定后总览仍应展示全部 2 个 PBC：%v", midOV["pbcs"])
	}
	if len(midOV["eventFlows"].([]any)) != 1 {
		t.Fatalf("部分绑定后跨 PBC 事件流不应丢失：%v", midOV["eventFlows"])
	}

	// 第二个候选 PBC 绑定到另一个新单元，不覆盖前一个。
	resp, second := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": runID, "pbcId": "PBC-002", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusCreated || second["unitId"] == unitID {
		t.Fatalf("第二个候选应绑定到不同单元：%d %v", resp.StatusCode, second)
	}
	// 全部绑定完成后：总览只保留真实单元草稿、候选列表清空，且跨 PBC API 依赖与事件流完整保留。
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, out)
	}
	if remCands, _ := out["candidates"].([]any); len(remCands) != 0 {
		t.Fatalf("全部候选绑定完成后候选列表应清空：%v", remCands)
	}
	ov := out["overview"].(map[string]any)
	if ov["available"] != true {
		t.Fatalf("绑定后总览应可用：%v", ov)
	}
	pbcs := ov["pbcs"].([]any)
	if len(pbcs) != 2 {
		t.Fatalf("绑定后应汇总两个单元的各一张 PBC 卡片：%v", pbcs)
	}
	for _, raw := range pbcs {
		card := raw.(map[string]any)
		if card["unit"] == "" || card["source"] != domain.ADProjectSourceDraft {
			t.Fatalf("绑定后的卡片应指向真实单元且来源为草稿：%v", card)
		}
	}
	if flows, _ := ov["eventFlows"].([]any); len(flows) != 1 {
		t.Fatalf("全部绑定后跨 PBC 事件流应继续保留：%v", flows)
	}
	if eps, _ := ov["endpoints"].([]any); len(eps) != 1 || eps[0] != "客户" {
		t.Fatalf("全部绑定后顶层端节点应只含真实角色「客户」：%v", eps)
	}
	hasSettleDep := false
	for _, raw := range ov["dependencies"].([]any) {
		d := raw.(map[string]any)
		if d["kind"] == "api" && d["path"] == "/settle" {
			hasSettleDep = true
		}
	}
	if !hasSettleDep {
		t.Fatalf("全部绑定后跨 PBC 东西向 API 依赖应保留：%v", ov["dependencies"])
	}
}

func TestADOverviewBindRefusesToOverwriteExistingUnitAD(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "拒绝覆盖已有 AD")
	brd := "# 需求\n\n## 业务需求\n\n- 客户提交申请\n"
	ver := aiDraftConfirmedBRD(t, h, proj, brd)
	runID := "adrun-overwrite"
	seedOverviewDoneRun(t, h, proj, runID, ver, brd, overviewSnapshotDesign())

	// 已有同名 PBC 单元且已有 AD：候选预览标明不能绑定，绑定接口 409 且不覆盖。
	createProjectUnit(t, h, proj, "u-exist", "受理")
	seedProjectUnitAD(t, h, "u-exist", "受理", "受理", "已有职责")
	before := adDesignViewOf(t, h, "u-exist", RolePA)

	_, cand := h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview/candidate?pbc=PBC-001&runId="+runID, nil, RolePA)
	if cand["canBind"] != false || !strings.Contains(cand["bindBlocked"].(string), "已有 AD") {
		t.Fatalf("已有 AD 的单元应阻止绑定预览：%v", cand)
	}
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": runID, "pbcId": "PBC-001", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusConflict || out["code"] != "UNIT_AD_EXISTS" {
		t.Fatalf("已有 AD 的单元应拒绝覆盖：%d %v", resp.StatusCode, out)
	}
	after := adDesignViewOf(t, h, "u-exist", RolePA)
	if before["version"] != after["version"] || before["etag"] != after["etag"] {
		t.Fatalf("拒绝绑定后已有单元 AD 不得变化：%v -> %v", before["version"], after["version"])
	}

	// 关联已有但尚无 AD 的单元：显式 unitId，不新建单元，写入草稿后可编辑。
	createProjectUnit(t, h, proj, "u-unbound", "待绑受理")
	resp, out = h.do(t, http.MethodPost, "/api/projects/"+proj+"/ad-overview/bind",
		map[string]any{"runId": runID, "pbcId": "PBC-001", "unitId": "u-unbound", "confirm": true}, RolePA)
	if resp.StatusCode != http.StatusCreated || out["unitId"] != "u-unbound" {
		t.Fatalf("应关联到指定的无 AD 单元：%d %v", resp.StatusCode, out)
	}
	view := adDesignViewOf(t, h, "u-unbound", RolePA)
	if view["source"] != domain.ADDesignSourceDraft || view["actions"].(map[string]any)["canEdit"] != true {
		t.Fatalf("关联后应可编辑草稿：%v", view)
	}
	uv, _ := h.bff.loadUnits(t.Context())
	if len(uv.Units) != 2 {
		t.Fatalf("关联已有单元不应新建单元：%+v", uv.Units)
	}
}

func TestADOverviewKeepsAuthorizedADAlongsideBlockedRun(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "旧有效 AD 与独立运行状态")
	createProjectUnit(t, h, proj, "u-valid", "既有单元")
	seedProjectUnitAD(t, h, "u-valid", "既有单元", "既有单元", "负责既有职责")
	sv := adStructureViewOf(t, h, "u-valid", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=u-valid", map[string]any{
		"adVersion": sv["version"], "expected": sv["etag"], "note": "既有授权",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("授权既有 AD 失败：%d %v", resp.StatusCode, out)
	}
	before := adDesignViewOf(t, h, "u-valid", RolePA)

	brd := "# 需求\n\n## 业务需求\n\n- 客户提交申请\n"
	ver := aiDraftConfirmedBRD(t, h, proj, brd)
	seedOverviewBlockedRun(t, h, proj, "adrun-blocked-old", ver, brd)
	h.bff.WorkerModel = (&aiDraftLLM{reply: "{}"}).start(t)
	resp, out = h.do(t, http.MethodGet, "/api/projects/"+proj+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview：%d %v", resp.StatusCode, out)
	}
	ov := out["overview"].(map[string]any)
	if ov["available"] != true {
		t.Fatalf("旧有效 AD 仍应支撑总览：%v", ov)
	}
	src := ov["sources"].([]any)[0].(map[string]any)
	if src["source"] != domain.ADProjectSourceStructure || src["authorized"] != true || src["unit"] != "u-valid" {
		t.Fatalf("总览来源应仍是旧有效 AD 且已授权：%v", src)
	}
	dr := out["designRun"].(map[string]any)
	if dr["status"] != "blocked" || dr["stage"] != "A" && dr["stage"] != "B" {
		t.Fatalf("运行状态应独立显示阻塞：%v", dr)
	}
	// 续跑/失败都不改旧有效 AD 或其授权。
	acts := out["actions"].(map[string]any)
	if acts["canResume"] != true {
		t.Fatalf("阻塞运行应可续跑：%v", acts)
	}
	after := adDesignViewOf(t, h, "u-valid", RolePA)
	if before["version"] != after["version"] || before["etag"] != after["etag"] || after["authorization"].(map[string]any)["authorized"] != true {
		t.Fatalf("旧有效 AD 与授权不得被运行状态覆盖：before=%v after=%v", before["version"], after["version"])
	}
}
