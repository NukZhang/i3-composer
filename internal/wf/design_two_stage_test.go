package wf_test

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestDesignMacroModeRunsOnlyABAndFinishesAtB(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	proj := "p1"
	m.reply = map[string]string{domain.ADDesignStageB: fixtureB}
	// C–F 不给任何回答：若误调会直接失败。

	in := wf.DesignRunInput{
		RunID: "adrun-macro-1", ProjectID: proj, Scope: domain.ADDesignScopeSystem,
		Mode: domain.ADDesignModeMacro, BRDVersion: "0.1",
	}
	resA, err := acts.DesignStageA(t.Context(), wf.DesignStageInput{DesignRunInput: in, Stage: domain.ADDesignStageA, OpID: "macro/A"})
	if err != nil || resA.State != wf.DesignStageDone {
		t.Fatalf("阶段 A 应完成：err=%v res=%+v", err, resA)
	}
	resB, err := acts.DesignStageB(t.Context(), wf.DesignStageInput{DesignRunInput: in, Stage: domain.ADDesignStageB, OpID: "macro/B"})
	if err != nil || resB.State != wf.DesignStageDone {
		t.Fatalf("阶段 B 应完成：err=%v res=%+v", err, resB)
	}
	if m.count(domain.ADDesignStageB) != 1 || m.count(domain.ADDesignStageC) != 0 {
		t.Fatalf("macro 模式只应调用 B 阶段一次、不调用 C：%v", m.calls)
	}
	facts, err := log.Load(t.Context(), store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		t.Fatal(err)
	}
	rv := runs.ADDesignRunOf("adrun-macro-1")
	if rv == nil || rv.State != domain.ADDesignStateDone || rv.Stage != domain.ADDesignStageB {
		t.Fatalf("macro 运行应在 B 阶段收口为 done：%+v", rv)
	}
	if rv.Design == nil || len(rv.Design.PBCs) != 1 || len(rv.Design.Tables) != 0 || len(rv.Design.APIs) != 0 {
		t.Fatalf("macro 快照应含 PBC 战略模型且不含过早拍板的表与接口：%+v", rv.Design)
	}
}

func TestDesignPBCDetailInjectsPRDATProtoAndWritesUnitDraft(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	proj := "p1"
	ctx := t.Context()

	// 1. 先跑完项目宏观 AD（A + B）。
	m.reply[domain.ADDesignStageB] = fixtureB
	macroIn := wf.DesignRunInput{
		RunID: "adrun-macro-base", ProjectID: proj, Scope: domain.ADDesignScopeSystem,
		Mode: domain.ADDesignModeMacro, BRDVersion: "0.1",
	}
	if _, err := acts.DesignStageA(ctx, wf.DesignStageInput{DesignRunInput: macroIn, Stage: "A", OpID: "m/A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := acts.DesignStageB(ctx, wf.DesignStageInput{DesignRunInput: macroIn, Stage: "B", OpID: "m/B"}); err != nil {
		t.Fatal(err)
	}

	// 2. 创建交付单元并写入 PRD、AT 与原型导入记录。
	unitID := "pbc-accept"
	if err := log.Ensure(ctx, unitID); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: "验收", Code: "PBC-ACCEPT", Kind: "pbc", Proj: proj, Responsibility: "负责完工验收",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unitID, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.2", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 验收域 PRD\n- 承包商上传完工凭证后触发运行主管复核",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unitID, store.FactArtifactDrafted, "QA", domain.Version{
		T: domain.AT, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 验收域 AT\n- AT-PBC-01: 重复验收必须返回拒绝",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unitID, store.FactPrototypeImported, "UI", store.PrototypeImport{
		FileName: "acceptance-workbench.html", MediaType: "text/html", Digest: "sha256:proto1",
	}); err != nil {
		t.Fatal(err)
	}

	// 3. 跑阶段二 pbc_detail（C → D → E → F）。
	m.reply[domain.ADDesignStageC] = fixtureC
	m.reply[domain.ADDesignStageD] = fixtureD
	m.reply[domain.ADDesignStageE] = fixtureE
	m.reply[domain.ADDesignStageF] = fixtureF

	var syncCalls []string
	acts.D.SyncUnitRepoDoc = func(uid, actor, message string) {
		syncCalls = append(syncCalls, uid+"|"+actor+"|"+message)
	}

	pbcIn := wf.DesignRunInput{
		RunID: "adrun-pbc-detail-1", ProjectID: proj, Scope: "pbc:" + unitID,
		Mode: domain.ADDesignModePBCDetail, UnitID: unitID, PBCID: "PBC-001",
		MacroRunID: "adrun-macro-base", BRDVersion: "0.1",
		ProtoSummary: "原型文件：acceptance-workbench.html\n- 按钮：提交完工申请",
	}
	for _, st := range []string{"C", "D", "E", "F"} {
		step := wf.DesignStageInput{DesignRunInput: pbcIn, Stage: st, OpID: "pbc/" + st}
		var res wf.DesignStageResult
		var err error
		switch st {
		case "C":
			res, err = acts.DesignStageC(ctx, step)
		case "D":
			res, err = acts.DesignStageD(ctx, step)
		case "E":
			res, err = acts.DesignStageE(ctx, step)
		case "F":
			res, err = acts.DesignStageF(ctx, step)
		}
		if err != nil || res.State != wf.DesignStageDone {
			t.Fatalf("pbc_detail 阶段 %s 应完成：err=%v res=%+v", st, err, res)
		}
	}

	// 4. 校验模型 C / D / E 阶段收到的上下文均真实注入 PRD / AT / 原型摘要。
	for _, st := range []string{domain.ADDesignStageC, domain.ADDesignStageD, domain.ADDesignStageE} {
		got, ok := m.last(st)
		if !ok || got.PBCContext == nil {
			t.Fatalf("阶段 %s 应注入 PBCContext", st)
		}
		if !strings.Contains(got.PBCContext.PRDText, "验收域 PRD") ||
			!strings.Contains(got.PBCContext.ATText, "AT-PBC-01") ||
			!strings.Contains(got.PBCContext.ProtoSummary, "acceptance-workbench.html") {
			t.Fatalf("阶段 %s PBCContext 应完整注入 PRD / AT / 原型摘要：%+v", st, got.PBCContext)
		}
	}

	// 5. 校验完成后已自动写入单元 AD 草稿，并记录 SourceVersions（含 Proto）与包含 PRD + AT 的 DF 引用。
	unitFacts, err := log.Load(ctx, unitID)
	if err != nil {
		t.Fatal(err)
	}
	uv, err := store.Project(unitID, unitFacts)
	if err != nil {
		t.Fatal(err)
	}
	adVer, ok := domain.LatestVersion(uv.Versions, domain.AD)
	if !ok || adVer.Structured == nil {
		t.Fatalf("完成后应写入单元 AD 结构化草稿：%+v", uv.Versions[domain.AD])
	}
	if adVer.V != "1.0.1" {
		t.Fatalf("无前置骨架草稿时首版详细 AD 应自然落为 1.0.1，实得 %q", adVer.V)
	}
	if adVer.Structured.StageScope != domain.ADStageScopePBCDetail {
		t.Fatalf("StageScope 应为 pbc_detail，实得 %q", adVer.Structured.StageScope)
	}
	sv := adVer.Structured.SourceVersions
	if sv == nil || sv.PRD != "1.0.2" || sv.AT != "1.0.1" || sv.MacroRunID != "adrun-macro-base" || sv.Proto == "" || sv.ProtoDigest != "sha256:proto1" {
		t.Fatalf("SourceVersions 应记录上游 PRD/AT/Macro/Proto 版本号与摘要：%+v", sv)
	}
	hasPRDRef, hasATRef := false, false
	for _, r := range adVer.DF {
		if r.T == domain.PRD && r.V == "1.0.2" {
			hasPRDRef = true
		}
		if r.T == domain.AT && r.V == "1.0.1" {
			hasATRef = true
		}
	}
	if !hasPRDRef || !hasATRef {
		t.Fatalf("单元 AD 草稿 DF 应包含 PRD 1.0.2 与 AT 1.0.1：%+v", adVer.DF)
	}
	// 6. 校验落稿同时持久化了带机读标记的完整 Markdown，且无假冲突并触发一次仓库同步。
	if !domain.IsGeneratedADMarkdown(adVer.MD) {
		t.Fatalf("writePBCDetailDraft 应持久化带机读标记的完整 AD Markdown，实得：\n%s", adVer.MD)
	}
	if !strings.Contains(adVer.MD, "验收") || !strings.Contains(adVer.MD, "sourceVersions") && !strings.Contains(adVer.MD, "adrun-macro-base") {
		t.Fatalf("持久化 AD Markdown 应包含 PBC 名称与上游宏观 RunID：\n%s", adVer.MD)
	}
	resolved := domain.ResolveADStructure(unitID, adVer)
	if len(resolved.Conflicts) != 0 {
		t.Fatalf("自动生成的 AD Markdown 不应触发假冲突：%v", resolved.Conflicts)
	}
	if len(syncCalls) != 1 || !strings.HasPrefix(syncCalls[0], unitID+"|") {
		t.Fatalf("首次落稿应触发一次 SyncUnitRepoDoc，实得：%v", syncCalls)
	}
	// 幂等重放阶段 F 不应重复写入草稿或重复触发仓库同步。
	if _, err := acts.DesignStageF(ctx, wf.DesignStageInput{DesignRunInput: pbcIn, Stage: "F", OpID: "pbc/F"}); err != nil {
		t.Fatalf("幂等重放阶段 F 失败：%v", err)
	}
	if len(syncCalls) != 1 {
		t.Fatalf("幂等重放阶段 F 不应重复触发 SyncUnitRepoDoc，实得：%v", syncCalls)
	}
}

func TestDesignPBCDetailResolvesBindingWithoutPriorADDraft(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	proj := "p1"
	ctx := t.Context()

	// 先跑完两次宏观运行，确保即使存在更新的宏观快照，也优先遵循单元绑定事实指向的 RunID。
	m.reply[domain.ADDesignStageB] = fixtureB
	macroOld := wf.DesignRunInput{
		RunID: "adrun-z-first", ProjectID: proj, Scope: domain.ADDesignScopeSystem,
		Mode: domain.ADDesignModeMacro, BRDVersion: "0.1",
	}
	if _, err := acts.DesignStageA(ctx, wf.DesignStageInput{DesignRunInput: macroOld, Stage: "A", OpID: "m1/A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := acts.DesignStageB(ctx, wf.DesignStageInput{DesignRunInput: macroOld, Stage: "B", OpID: "m1/B"}); err != nil {
		t.Fatal(err)
	}
	macroNew := wf.DesignRunInput{
		RunID: "adrun-a-second", ProjectID: proj, Scope: domain.ADDesignScopeSystem,
		Mode: domain.ADDesignModeMacro, BRDVersion: "0.1",
	}
	if _, err := acts.DesignStageA(ctx, wf.DesignStageInput{DesignRunInput: macroNew, Stage: "A", OpID: "m2/A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := acts.DesignStageB(ctx, wf.DesignStageInput{DesignRunInput: macroNew, Stage: "B", OpID: "m2/B"}); err != nil {
		t.Fatal(err)
	}

	// 创建自定义名称单元，只写 FactADDesignPBCBound（不写 AD 1.0.1 骨架）和 PRD 1.0.1。
	unitID := "pbc-custom-bound"
	if err := log.Ensure(ctx, unitID); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", store.Unit{
		ID: unitID, Name: "自定义名称单元", Code: "PBC-CUSTOM", Kind: "pbc", Proj: proj,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, store.ADDesignLedger, store.FactADDesignPBCBound, "PA", store.ADDesignBinding{
		ProjectID: proj, RunID: "adrun-z-first", PBCID: "PBC-001", PBCName: "验收",
		UnitID: unitID, UnitName: "自定义名称单元",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unitID, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 自定义名称单元 PRD\n- 完工验收闭环",
	}); err != nil {
		t.Fatal(err)
	}

	m.reply[domain.ADDesignStageC] = fixtureC
	m.reply[domain.ADDesignStageD] = fixtureD
	m.reply[domain.ADDesignStageE] = fixtureE
	m.reply[domain.ADDesignStageF] = fixtureF
	// 不显式传 PBCID 与 MacroRunID，验证 loadPBCDesignContext 仅凭 FactADDesignPBCBound 精准锁定。
	pbcIn := wf.DesignRunInput{
		RunID: "adrun-pbc-from-binding", ProjectID: proj, Scope: "pbc:" + unitID,
		Mode: domain.ADDesignModePBCDetail, UnitID: unitID, BRDVersion: "0.1",
	}
	for _, st := range []string{"C", "D", "E", "F"} {
		step := wf.DesignStageInput{DesignRunInput: pbcIn, Stage: st, OpID: "pbcb/" + st}
		var res wf.DesignStageResult
		var err error
		switch st {
		case "C":
			res, err = acts.DesignStageC(ctx, step)
		case "D":
			res, err = acts.DesignStageD(ctx, step)
		case "E":
			res, err = acts.DesignStageE(ctx, step)
		case "F":
			res, err = acts.DesignStageF(ctx, step)
		}
		if err != nil || res.State != wf.DesignStageDone {
			t.Fatalf("仅凭绑定事实执行阶段 %s 应完成：err=%v res=%+v", st, err, res)
		}
	}
	unitFacts, err := log.Load(ctx, unitID)
	if err != nil {
		t.Fatal(err)
	}
	uv, err := store.Project(unitID, unitFacts)
	if err != nil {
		t.Fatal(err)
	}
	adVer, ok := domain.LatestVersion(uv.Versions, domain.AD)
	if !ok || adVer.V != "1.0.1" || adVer.Structured == nil || adVer.Structured.SourceVersions == nil {
		t.Fatalf("应直接产出首版详细 AD 1.0.1：%+v", uv.Versions[domain.AD])
	}
	if adVer.Structured.SourceVersions.MacroRunID != "adrun-z-first" {
		t.Fatalf("应优先锁定绑定事实指向的 adrun-z-first，实得 %q", adVer.Structured.SourceVersions.MacroRunID)
	}
}
