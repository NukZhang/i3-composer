package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestTwoStageModesAndStageOrder(t *testing.T) {
	if got := ADDesignStagesForMode(ADDesignModeMacro, ""); !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("macro 模式应仅执行 A→B，实得 %v", got)
	}
	if got := ADDesignStagesForMode(ADDesignModePBCDetail, ""); !slices.Equal(got, []string{"C", "D", "E", "F"}) {
		t.Fatalf("pbc_detail 模式应执行 C→F，实得 %v", got)
	}
	if got := ADDesignStagesForMode(ADDesignModePBCDetail, "D"); !slices.Equal(got, []string{"D", "E", "F"}) {
		t.Fatalf("pbc_detail 从 D 续跑应执行 D→F，实得 %v", got)
	}
	if got := ADDesignStagesForMode(ADDesignModeFull, ""); !slices.Equal(got, []string{"A", "B", "C", "D", "E", "F"}) {
		t.Fatalf("full 模式应执行 A→F，实得 %v", got)
	}
	if ADDesignFinalStage(ADDesignModeMacro) != ADDesignStageB {
		t.Fatalf("macro 终点应为 B")
	}
	if _, ok := ADDesignNextStageForMode(ADDesignModeMacro, ADDesignStageB); ok {
		t.Fatalf("macro 模式下 B 后不应有下一阶段")
	}
	if ADDesignIsProjectRun("pbc:unit-1", ADDesignModePBCDetail) {
		t.Fatalf("pbc_detail 不应算作项目级运行")
	}
	if !ADDesignIsProjectRun("system", ADDesignModeMacro) {
		t.Fatalf("system + macro 应算作项目级运行")
	}
}

func TestMacroSkeletonBlocksConfirmAndAuthorize(t *testing.T) {
	skeleton := StampADSchemaVersion(ADContract{
		StageScope: ADStageScopeMacroSkeleton,
		Domains:    []ADDomain{{ID: "DOM-001", Name: "空间管理"}},
		Subdomains: []ADSubdomain{{ID: "SUB-001", Name: "空间台账", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{
			{ID: "CTX-001", Name: "空间上下文", SubdomainID: "SUB-001"},
		},
		PBCs: []ADPBC{{ID: "PBC-001", Name: "空间域", Responsibility: "管理园区与楼宇", ContextID: "CTX-001"}},
	})
	if !skeleton.IsMacroSkeleton() {
		t.Fatal("纯战略骨架应判定为 IsMacroSkeleton=true")
	}
	// 草稿闸允许落账，不阻断。
	draftIssues := ValidateADDesignForGate(ADGateDraft, "pbc-space", skeleton, nil, false)
	if len(GateBlockingIssues(ADGateDraft, draftIssues)) != 0 {
		t.Fatalf("宏观骨架写入草稿不应被草稿闸阻断：%v", draftIssues)
	}
	// 确认闸与授权闸必须以 CodeMacroSkeletonIncomplete 阻断。
	for _, gate := range []ADGate{ADGateConfirm, ADGateAuthorize, ADGateCodegen} {
		issues := ValidateADDesignForGate(gate, "pbc-space", skeleton, nil, false)
		blocking := GateBlockingIssues(gate, issues)
		found := false
		for _, is := range blocking {
			if is.Code == CodeMacroSkeletonIncomplete && is.Path == "stageScope" {
				found = true
			}
		}
		if !found {
			t.Fatalf("闸 %s 必须以 %s @ stageScope 阻断宏观骨架，实得 %+v", gate, CodeMacroSkeletonIncomplete, blocking)
		}
	}
}

func TestDetectADUpstreamDrift(t *testing.T) {
	recorded := &ADSourceVersions{
		BRD: "0.1", BRDDigest: "sha256:brd1",
		MacroRunID: "adrun-macro1", MacroAD: "adrun-macro1",
		PRD: "1.0.1", PRDDigest: "sha256:prd1",
		AT: "1.0.1", ATDigest: "sha256:at1",
	}
	same := *recorded
	if d := DetectADUpstreamDrift(false, recorded, &same, nil); d.Stale {
		t.Fatalf("上游未变不应报漂移：%+v", d)
	}
	// 宏观骨架尚未生成详细 AD，不报漂移。
	updated := same
	updated.PRD = "1.0.2"
	updated.PRDDigest = "sha256:prd2"
	if d := DetectADUpstreamDrift(true, recorded, &updated, nil); d.Stale {
		t.Fatalf("宏观骨架不应报漂移：%+v", d)
	}
	// PRD + AT 均更新，应准确检出并给出清晰原因。
	updated.AT = "1.0.2"
	updated.ATDigest = "sha256:at2"
	updated.Proto = "1.0.1"
	d := DetectADUpstreamDrift(false, recorded, &updated, nil)
	if !d.Stale || !d.PRDStale || !d.ATStale || !d.ProtoStale {
		t.Fatalf("应检出 PRD/AT/Proto 漂移：%+v", d)
	}
	joined := strings.Join(d.Reasons, "；")
	if !strings.Contains(joined, "PRD 已更新至 1.0.2") || !strings.Contains(joined, "AT 已更新至 1.0.2") {
		t.Fatalf("漂移原因应含版本号对比：%q", joined)
	}
}

func TestBuildPBCProtoSummaryFromHTML(t *testing.T) {
	raw := []byte(`<!doctype html><html><head><title>设备台账工作台</title>
		<style>.hidden { color: red; } /* style-noise-marker */</style>
		<script>console.log("script-noise-marker");</script>
	</head><body>
		<nav><a class="nav-item">台账总览</a><button role="tab">巡检记录</button></nav>
		<h1>设备台账</h1><h2>筛选条件</h2>
		<form>
			<input type="search" placeholder="搜索设备编号或名称" />
			<select aria-label="运行状态"><option>运行中</option><option>维修中</option><option>已报废</option></select>
			<label>设备编号</label><input placeholder="输入编码" />
			<button>新增设备</button><button>批量导出</button>
		</form>
		<table><thead><tr><th>编码</th><th>状态</th><th>所属空间</th></tr></thead>
		<tbody><tr><td>DEV-01</td><td><span class="status-badge">正常待检</span></td><td>A栋3层</td></tr></tbody></table>
	</body></html>`)
	sum := BuildPBCProtoSummaryFromHTML("device-list.html", raw, 2000)
	for _, want := range []string{
		"device-list.html", "设备台账工作台",
		"导航与页签", "台账总览", "巡检记录",
		"表格列/展示字段", "编码", "所属空间",
		"表单字段与输入项", "设备编号",
		"筛选条件与选项", "搜索设备编号或名称", "运行状态(运行中/维修中/已报废)",
		"状态标签", "正常待检",
		"主要操作按钮", "新增设备", "批量导出",
	} {
		if !strings.Contains(sum, want) {
			t.Fatalf("原型摘要应提取 %q，实得：\n%s", want, sum)
		}
	}
	for _, noise := range []string{"script-noise-marker", "style-noise-marker"} {
		if strings.Contains(sum, noise) {
			t.Fatalf("原型摘要必须剥离 script/style 噪音 %q：\n%s", noise, sum)
		}
	}
}

func TestADDesignPromptInjectsPBCContext(t *testing.T) {
	pctx := &ADPBCDesignContext{
		UnitID: "unit-space", UnitName: "空间域", PBCID: "PBC-001", PBCName: "空间域",
		Responsibility: "管理园区楼宇房间",
		MacroSummary:   "- 兄弟 PBC PBC-002《工单域》：工单调度",
		PRDVersion:     "1.0.2", PRDText: "# 空间域 PRD\n支持楼宇与房间分级查询",
		ATVersion:      "1.0.1", ATText: "Given 已有楼宇 When 创建房间 Then 成功返回房间ID",
		ProtoVersion:   "1.0.1", ProtoSummary: "原型文件：space.html\n- 状态标签：启用、停用\n- 主要操作按钮：新建楼宇",
	}
	base := StampADSchemaVersion(ADContract{PBCs: []ADPBC{{ID: "PBC-001", Name: "空间域"}}})
	run := ADDesignRun{RunID: "adrun-pbc1", Scope: "pbc:unit-space", Mode: ADDesignModePBCDetail, BRDVersion: "0.1"}

	checks := []struct {
		stage, sub, wantHint string
	}{
		{ADDesignStageC, "", "聚合命令（commands）"},
		{ADDesignStageD, ADDesignStageD1, "核对物理表字段（columns）"},
		{ADDesignStageD, ADDesignStageD2, "一一对应的南北向 API"},
		{ADDesignStageE, "", "对齐用例（useCases）与验收场景"},
	}
	for _, tc := range checks {
		_, user, ok := ADDesignPrompt(ADStageInput{
			Run: run, Stage: tc.stage, SubStage: tc.sub, Base: base, PBCContext: pctx,
		})
		if !ok {
			t.Fatalf("阶段 %s/%s 应产出提示词", tc.stage, tc.sub)
		}
		for _, want := range []string{"PBC-001", "PBC-002", "空间域 PRD", "Given 已有楼宇", "新建楼宇", "启用、停用", tc.wantHint} {
			if !strings.Contains(user, want) {
				t.Fatalf("阶段 %s/%s 提示词应注入 %q，实际：\n%s", tc.stage, tc.sub, want, user)
			}
		}
	}
}

func TestPBCDetailStageEDoesNotBlockOnOtherPBCRequirements(t *testing.T) {
	c := StampADSchemaVersion(ADContract{
		StageScope: ADStageScopePBCDetail,
		Requirements: []ADRequirement{
			{ID: "REQ-001", Title: "本 PBC 需求", Text: "空间管理"},
			{ID: "REQ-002", Title: "兄弟 PBC 需求", Text: "计费结算"},
		},
		BusinessRules: []ADBusinessRule{
			{ID: "RUL-001", Statement: "空间名称唯一", RequirementIDs: []string{"REQ-001"}},
			{ID: "RUL-002", Statement: "账单不可重复扣费", RequirementIDs: []string{"REQ-002"}},
		},
		Actors: []ADActor{{ID: "ACT-001", Name: "管理员"}},
		PBCs:   []ADPBC{{ID: "PBC-001", Name: "空间域", Responsibility: "空间", ContextID: "CTX-001"}},
		Domains: []ADDomain{{ID: "DOM-001", Name: "园区"}},
		Subdomains: []ADSubdomain{{ID: "SUB-001", Name: "空间", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "空间上下文", SubdomainID: "SUB-001"}},
		Aggregates: []ADAggregate{{ID: "AGG-001", Name: "空间", Root: "空间", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "空间"}}}},
		Tables: []ADTable{{ID: "TBL-001", Name: "space", AggregateID: "AGG-001", PBCID: "PBC-001", Columns: []ADColumn{{ID: "COL-001", Name: "id", PrimaryKey: true}}}},
		UseCases: []ADUseCase{{ID: "UC-001", Name: "维护空间", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{
			ID: "AT-001", Name: "新建空间", Given: "已登录", When: "创建空间", Then: "返回成功",
			UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
		}},
	})
	issues := ValidateADDesignStage(ADDesignStageE, c)
	if blocking := BlockingDesignIssues(issues); len(blocking) > 0 {
		t.Fatalf("pbc_detail 已覆盖本 PBC 需求时，兄弟 PBC 需求未覆盖不应阻断阶段 E：%+v", blocking)
	}
}
