package wf_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type fakeSpecKitRunner struct {
	specCalls   atomic.Int32
	planCalls   atomic.Int32
	reviewCalls atomic.Int32

	specOut   wf.SpecKitOutput
	specErr   error
	planOut   wf.SpecKitOutput
	planErr   error
	reviewOut wf.SpecKitOutput
	reviewErr error
}

func (f *fakeSpecKitRunner) GenerateSpec(_ context.Context, _, _ string, _ *store.View) (wf.SpecKitOutput, error) {
	f.specCalls.Add(1)
	return f.specOut, f.specErr
}

func (f *fakeSpecKitRunner) GeneratePlan(_ context.Context, _, _ string, _ *store.View) (wf.SpecKitOutput, error) {
	f.planCalls.Add(1)
	return f.planOut, f.planErr
}

func (f *fakeSpecKitRunner) GenerateReview(_ context.Context, _, _ string, _ *store.View) (wf.SpecKitOutput, error) {
	f.reviewCalls.Add(1)
	return f.reviewOut, f.reviewErr
}

func setupSpecStageFixture(t *testing.T, mode string) (*store.Store, *pipeline.Pipeline, wf.Input, func()) {
	t.Helper()
	ds := httptest.NewServer(newFakeState())
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	exec, err := pipeline.New(log, t.TempDir())
	if err != nil {
		ds.Close()
		t.Fatal(err)
	}
	const pbc = "pbc-spec-stages"
	if _, err := log.Append(ctx, pbc, store.FactPBCCreated, "PA", map[string]any{"name": "项目评审"}); err != nil {
		ds.Close()
		t.Fatal(err)
	}
	for _, ver := range []domain.Version{
		{T: domain.PRD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "# 单元 PRD\n支持按部门筛选项目。"},
		{T: domain.AD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "# 单元 AD\nGo HTTP 服务 + SQLite 持久化。"},
		{T: domain.AT, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualUpload, MD: "### AT-01 部门筛选\n- Given 已有项目\n- When 按部门筛选\n- Then 仅返回匹配项"},
		{T: domain.Backlog, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManualImport, MD: "## US-05 按立项部门筛选项目"},
	} {
		if _, err := log.Append(ctx, pbc, store.FactArtifactDrafted, "BA", ver); err != nil {
			ds.Close()
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: "US-05", Title: "按立项部门筛选项目", Kind: "Story", Type: "feature", Mode: mode,
		PBC: pbc, Owner: "x-fe", Run: "idea", St: "todo",
		Accept:   []string{"当选择立项部门时，则列表仅展示该部门项目"},
		Data:     []string{"project.department"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		Steps: []store.Step{
			{K: "artifacts", N: "生成源码", St: "todo"},
			{K: "converge", N: "收敛过期", St: "todo"},
			{K: "commit", N: "原子提交", St: "todo"},
			{K: "test", N: "测试", St: "todo"},
			{K: "build", N: "构建产物", St: "todo"},
			{K: "tag", N: "打 tag 进池", St: "todo", Human: true},
		},
	}); err != nil {
		ds.Close()
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, pbc, store.FactItemCreated, "BA", store.Item{
		ID: "T-051", Title: "实现部门筛选 API", Kind: "Task", Parent: "US-05", PT: 2, Owner: "x-fe", PBC: pbc, Run: "idea", St: "todo",
	}); err != nil {
		ds.Close()
		t.Fatal(err)
	}
	facts, err := log.Load(ctx, pbc)
	if err != nil {
		ds.Close()
		t.Fatal(err)
	}
	in := wf.Input{
		ItemID:        "US-05",
		PBC:           pbc,
		Title:         "按立项部门筛选项目",
		Type:          "feature",
		Env:           "test",
		Mode:          mode,
		RunSpecStages: true,
		OrdinaryStart: &wf.OrdinaryStart{
			OpID:     "pbc_spec_stages_US-05/ordinary/claim",
			By:       "DA",
			AfterSeq: len(facts),
		},
	}
	return log, exec, in, ds.Close
}

func TestFastDeliverySpecStagesWithModelAndIdempotency(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
	defer cleanup()
	ctx := t.Context()

	runner := &fakeSpecKitRunner{
		specOut: wf.SpecKitOutput{
			Kind:      "ai",
			Model:     "deepseek-v4.1-flash",
			Tokens:    320,
			Ms:        810,
			RequestID: "req-spec-1",
			Text:      "## 1. 业务目标\n按部门筛选。\n## 4. 待澄清问题\n1. 是否支持多选部门？（推荐：首版单选）",
			Questions: []string{"是否支持多选部门？（推荐：首版单选）"},
		},
		planOut: wf.SpecKitOutput{
			Kind:      "ai",
			Model:     "deepseek-v4.1-flash",
			Tokens:    410,
			Ms:        920,
			RequestID: "req-plan-1",
			Text:      "## 1. 澄清决议采纳\n首版单选。\n## 4. 实施任务与验收清单\n- [ ] 实现 department 查询参数",
		},
		reviewOut: wf.SpecKitOutput{
			Kind:      "ai",
			Model:     "deepseek-v4.1-flash",
			Tokens:    280,
			Ms:        740,
			RequestID: "req-rev-1",
			Text:      "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）",
		},
	}
	acts := &wf.Activities{D: wf.Deps{
		Log:     log,
		Exec:    deliveryFixtureExecutor(t, pipe),
		SpecKit: runner,
	}}

	// 注意：模拟 Dapr 先于 BFF 调度 SpecSpecify，验证不会破坏 RecordOrdinaryStart 凭据认领！
	for _, tc := range []struct {
		name string
		op   string
		fn   func(context.Context, wf.StepInput) (wf.StepResult, error)
	}{
		{"SpecSpecify", "run1/spec/specify", acts.SpecSpecify},
		{"SpecClarify", "run1/spec/clarify", acts.SpecClarify},
		{"SpecPlan", "run1/spec/plan", acts.SpecPlan},
	} {
		res, err := tc.fn(ctx, wf.StepInput{Input: in, Step: 0, OpID: tc.op})
		if err != nil || !res.OK {
			t.Fatalf("%s 失败：res=%+v err=%v", tc.name, res, err)
		}
	}

	// 幂等重放：相同 OpID 重复调用不得再次触发模型或重复落账
	for _, tc := range []struct {
		op string
		fn func(context.Context, wf.StepInput) (wf.StepResult, error)
	}{
		{"run1/spec/specify", acts.SpecSpecify},
		{"run1/spec/clarify", acts.SpecClarify},
		{"run1/spec/plan", acts.SpecPlan},
	} {
		res, err := tc.fn(ctx, wf.StepInput{Input: in, Step: 0, OpID: tc.op})
		if err != nil || !res.OK {
			t.Fatalf("幂等重放 %s 失败：res=%+v err=%v", tc.op, res, err)
		}
	}
	if runner.specCalls.Load() != 1 || runner.planCalls.Load() != 1 {
		t.Fatalf("幂等重放不应重复调用模型：spec=%d plan=%d", runner.specCalls.Load(), runner.planCalls.Load())
	}

	// 接着按新链路顺序执行：前 4 步（生成/收敛/提交/测试）→ 第 5/7 步 SpecReview → 第 6/7 步 Build → 第 7/7 步 Verified
	preReview := []func(context.Context, wf.StepInput) (wf.StepResult, error){
		acts.GenArtifacts, acts.Converge, acts.Commit, acts.Test,
	}
	for i, fn := range preReview {
		res, err := fn(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("run1/%d", i)})
		if err != nil || !res.OK {
			t.Fatalf("机器步骤 %d 失败：res=%+v err=%v", i, res, err)
		}
	}
	revRes, err := acts.SpecReview(ctx, wf.StepInput{Input: in, Step: 4, OpID: "run1/spec/review"})
	if err != nil || !revRes.OK {
		t.Fatalf("SpecReview 失败：res=%+v err=%v", revRes, err)
	}
	// 幂等重放 SpecReview
	_, _ = acts.SpecReview(ctx, wf.StepInput{Input: in, Step: 4, OpID: "run1/spec/review"})
	if runner.reviewCalls.Load() != 1 {
		t.Fatalf("SpecReview 幂等重放不应重复调用模型：%d", runner.reviewCalls.Load())
	}

	buildRes, err := acts.Build(ctx, wf.StepInput{Input: in, Step: 5, OpID: "run1/4"})
	if err != nil || !buildRes.OK {
		t.Fatalf("Build 失败：res=%+v err=%v", buildRes, err)
	}

	verRes, err := acts.Verified(ctx, wf.StepInput{Input: in, Step: 6, OpID: "run1/5"})
	if err != nil || !verRes.OK {
		t.Fatalf("Verified 失败：res=%+v err=%v", verRes, err)
	}

	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items["US-05"]
	if it == nil || len(it.Notes) != 4 {
		t.Fatalf("应落盘 4 条 Spec Kit 阶段事实，实际 %d 条：%+v", len(it.Notes), it.Notes)
	}
	if len(it.Steps) != 7 || it.Steps[4].K != "review" || it.Steps[4].St != "done" || it.Steps[5].K != "build" || it.Steps[5].St != "done" || it.Step != 6 {
		t.Fatalf("SpecReview 通过后应推进 7 步链路（review=done, build=done, step=6），实际 step=%d steps=%+v", it.Step, it.Steps)
	}
	wantActions := []string{"ai_specify", "clarify_auto_resolved", "ai_plan", "ai_review"}
	for i, want := range wantActions {
		if it.Notes[i].Action != want {
			t.Fatalf("第 %d 条 note 应为 %q，实际 %q", i, want, it.Notes[i].Action)
		}
	}
	// 验证手工上传的 PRD/AD/AT/Backlog 未被覆盖
	for _, art := range []domain.Artifact{domain.PRD, domain.AD, domain.AT, domain.Backlog} {
		ver, ok := domain.LatestVersion(v.Versions, art)
		if !ok || !domain.IsManualSource(ver.Source) {
			t.Fatalf("手工制品 %s 应被保留，实际 %+v", art, ver)
		}
	}
}

func TestSpecStagesReusesManualSpecAndFallbackWithoutModel(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
	defer cleanup()
	ctx := t.Context()

	// 1) 开工前已有手工/AI 生成的 spec.md → SpecSpecify 应复用不覆盖
	if _, err := log.Append(ctx, in.PBC, store.FactItemNote, "ai:manual-model", store.ItemNote{
		ID: "US-05", Kind: "ai", Action: "ai_specify", Stage: "specify",
		Model: "manual-model", Tokens: 100, Ms: 300,
		Text: "## 1. 业务目标\n人工提前确认的 spec.md。\n## 4. 待澄清问题\n无",
	}); err != nil {
		t.Fatal(err)
	}
	// 更新 AfterSeq 为写入 manual spec 之后的序列号
	facts, _ := log.Load(ctx, in.PBC)
	in.OrdinaryStart.AfterSeq = len(facts)

	runner := &fakeSpecKitRunner{
		planErr:   errors.New("model gateway timeout"),
		reviewErr: errors.New("model gateway timeout"),
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: deliveryFixtureExecutor(t, pipe), SpecKit: runner}}

	if res, err := acts.SpecSpecify(ctx, wf.StepInput{Input: in, Step: 0, OpID: "fb/spec/specify"}); err != nil || !res.OK {
		t.Fatalf("SpecSpecify 复用失败：%+v %v", res, err)
	}
	if runner.specCalls.Load() != 0 {
		t.Fatalf("已有 spec.md 时不应重复调用模型，实际 %d 次", runner.specCalls.Load())
	}

	// 0 个待澄清问题 → 应落 clarify_check
	if res, err := acts.SpecClarify(ctx, wf.StepInput{Input: in, Step: 0, OpID: "fb/spec/clarify"}); err != nil || !res.OK {
		t.Fatalf("SpecClarify 失败：%+v %v", res, err)
	}
	// 模型失败 → SpecPlan 走确定性基线模板（Kind="system", Model=""）
	if res, err := acts.SpecPlan(ctx, wf.StepInput{Input: in, Step: 0, OpID: "fb/spec/plan"}); err != nil || !res.OK {
		t.Fatalf("SpecPlan 降级失败：%+v %v", res, err)
	}
	// 模型失败 → SpecReview 落系统告警且返回 OK=true，放行进入第 6/7 步构建产物
	if res, err := acts.SpecReview(ctx, wf.StepInput{Input: in, Step: 4, OpID: "fb/spec/review"}); err != nil || !res.OK {
		t.Fatalf("SpecReview 失败不应阻断：%+v %v", res, err)
	}

	facts, _ = log.Load(ctx, in.PBC)
	v, _ := store.Project(in.PBC, facts)
	it := v.Items["US-05"]
	if len(it.Steps) != 7 || it.Steps[4].K != "review" || it.Steps[4].St != "skipped" {
		t.Fatalf("SpecReview 失败降级时 review 步应记为 skipped，实际 %+v", it.Steps)
	}
	if len(it.Notes) != 4 {
		t.Fatalf("期望 4 条 note（复用 spec + clarify_check + 降级 plan + review_skipped），实际 %d：%+v", len(it.Notes), it.Notes)
	}
	if !strings.Contains(it.Notes[0].Text, "人工提前确认的 spec.md") {
		t.Fatalf("不应覆盖原有 spec.md：%+v", it.Notes[0])
	}
	if it.Notes[1].Action != "clarify_check" {
		t.Fatalf("0 问题时应落 clarify_check，实际 %+v", it.Notes[1])
	}
	if it.Notes[2].Action != "ai_plan" || it.Notes[2].Kind != "system" || it.Notes[2].Model != "" || it.Notes[2].Tokens != 0 {
		t.Fatalf("降级 plan.md 必须显式标为 Kind=system 且不伪造模型/Token：%+v", it.Notes[2])
	}
	if !strings.Contains(it.Notes[2].Text, "T-051") {
		t.Fatalf("确定性 plan.md 应包含子任务 T-051：\n%s", it.Notes[2].Text)
	}
	if it.Notes[3].Action != "ai_review_skipped" || it.Notes[3].Kind != "system" {
		t.Fatalf("评审模型失败应落 ai_review_skipped：%+v", it.Notes[3])
	}
}

func TestSpecClarifyBlocksGuidedModeWithOpenQuestions(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "guided")
	defer cleanup()
	ctx := t.Context()

	runner := &fakeSpecKitRunner{
		specOut: wf.SpecKitOutput{
			Kind:      "ai",
			Model:     "deepseek-v4.1-flash",
			Text:      "## 1. 业务目标\n筛选。\n## 4. 待澄清问题\n1. 多选还是单选？",
			Questions: []string{"多选还是单选？"},
		},
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: deliveryFixtureExecutor(t, pipe), SpecKit: runner}}

	if res, err := acts.SpecSpecify(ctx, wf.StepInput{Input: in, Step: 0, OpID: "g/spec/specify"}); err != nil || !res.OK {
		t.Fatalf("SpecSpecify 失败：%+v %v", res, err)
	}
	clarRes, err := acts.SpecClarify(ctx, wf.StepInput{Input: in, Step: 0, OpID: "g/spec/clarify"})
	if err != nil {
		t.Fatalf("guided SpecClarify 不应返回系统错误：%v", err)
	}
	if clarRes.OK {
		t.Fatalf("guided 模式存在未答复澄清问题时必须暂停受阻，不得自动拍板：%+v", clarRes)
	}
}

func TestGenArtifactsPreservesWorkBuddyImportedPRDAndAT(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
	defer cleanup()
	ctx := t.Context()

	wbPRD := "# 设备域 PRD\n\n## 1. 业务目标与范围\nWorkBuddy 导入的真实业务需求。\n"
	wbAT := "# 设备域 AT\n\n### AT-01 正常创建\n- Given：操作人已登录\n- When：提交单据\n- Then：返回成功\n"
	if _, err := log.Append(ctx, in.PBC, store.FactArtifactDrafted, "WorkBuddy · mt01", domain.Version{
		T: domain.PRD, V: "1.0.1", Source: domain.SourceWorkBuddy, St: domain.StDraft, MD: wbPRD, Note: "WorkBuddy 导入 PRD",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, in.PBC, store.FactArtifactDrafted, "WorkBuddy · mt01", domain.Version{
		T: domain.AT, V: "1.0.1", Source: domain.SourceWorkBuddy, St: domain.StDraft, MD: wbAT, Note: "WorkBuddy 导入 AT",
	}); err != nil {
		t.Fatal(err)
	}
	factsBeforeStart, err := log.Load(ctx, in.PBC)
	if err != nil {
		t.Fatal(err)
	}
	in.OrdinaryStart.AfterSeq = len(factsBeforeStart)

	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: deliveryFixtureExecutor(t, pipe)}}
	if res, err := acts.GenArtifacts(ctx, wf.StepInput{Input: in, Step: 0, OpID: "wb-keep/0"}); err != nil || !res.OK {
		t.Fatalf("GenArtifacts 失败：res=%+v err=%v", res, err)
	}
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		t.Fatal(err)
	}
	prd, _ := domain.LatestVersion(v.Versions, domain.PRD)
	if prd.Source != domain.SourceWorkBuddy || prd.MD != wbPRD {
		t.Fatalf("WorkBuddy 导入的 PRD 不应被脚手架覆盖，实际 source=%q md=%q", prd.Source, prd.MD)
	}
	at, _ := domain.LatestVersion(v.Versions, domain.AT)
	if at.Source != domain.SourceWorkBuddy || at.MD != wbAT {
		t.Fatalf("WorkBuddy 导入的 AT 不应被脚手架覆盖，实际 source=%q md=%q", at.Source, at.MD)
	}
}
