package wf_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 构建前置：没有通过的评测不得生成（Gitee #IL48ZS T11）。
//
// 三条反向对照（PR 里写明的就是这三条）：
//   - 摘掉评测闸 → 「无评测被拦」变红；
//   - 改坏评测的独立性判定 → 领域层对应用例变红（internal/domain/ad_evaluation_test.go）；
//   - 把未知项改成按通过比例放过 → 分数用例变红（同上）。
//
// 这里只守执行侧：入口在 GenArtifacts，产出任何制品之前就要停住。

// evalFixture 准备一本带 v2 结构的账本。
type evalFixture struct {
	log  *store.Store
	c    domain.ADContract
	unit wf.UnitInfo
}

func newEvalFixture(t *testing.T) *evalFixture {
	t.Helper()
	ds := httptest.NewServer(newFakeState())
	t.Cleanup(ds.Close)
	ctx := context.Background()
	log := store.New(dapr.New(ds.URL), "fake")
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	unitID := "eval-unit"
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": unitID, "name": "评测单元", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(ctx, unitID); err != nil {
		t.Fatal(err)
	}
	c := atConfirmedContract()
	c.ExtractedFrom = "1.0.2"
	if _, err := log.Append(ctx, unitID, store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.2", At: "12-18 10:00", By: "x-architect", Source: "生成", St: domain.StDraft,
		MD:         "# 技术设计\n\n## 接口\n\n| 方法 | 路径 | 说明 |\n|---|---|---|\n| GET | `/api/accept` | 列表 |\n",
		Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	return &evalFixture{log: log, c: c, unit: wf.UnitInfo{ID: unitID, Name: "评测单元", Kind: "pbc"}}
}

// gen 跑一次 GenArtifacts。
func (f *evalFixture) gen(t *testing.T) wf.StepResult {
	t.Helper()
	acts := &wf.Activities{D: wf.Deps{Log: f.log, Exec: &atRecordingExecutor{}}}
	res, err := acts.GenArtifacts(context.Background(), wf.StepInput{
		Input: wf.Input{ItemID: "US-01", PBC: f.unit.ID, Title: "提交完工申请", Type: "new", Unit: &f.unit},
		Step:  0,
		OpID:  "op/eval",
	})
	if err != nil {
		t.Fatalf("GenArtifacts 返回错误：%v", err)
	}
	return res
}

// TestGenerationBlockedWithoutEvaluation 是第一条反向对照的上位用例：
// v2 设计没有评测记录时，生成停在入口，一个制品都不产出。
func TestGenerationBlockedWithoutEvaluation(t *testing.T) {
	f := newEvalFixture(t)
	res := f.gen(t)
	if res.OK || !strings.Contains(res.Detail, domain.CodeADEvaluationRequired) {
		t.Fatalf("没有评测时生成必须被拦并点名 AD_EVALUATION_REQUIRED：%+v", res)
	}
	if n := len(loadEvaluations(t, f.log, f.unit.ID)); n != 0 {
		t.Fatalf("被拦的生成不该落评测：%d", n)
	}
	facts, err := f.log.Load(context.Background(), f.unit.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 只应有夹具那一条 AD 草稿，没有别的制品上链。
	drafts := 0
	for _, fact := range facts {
		if fact.Type == store.FactArtifactDrafted {
			drafts++
		}
	}
	if drafts != 1 {
		t.Fatalf("被拦的生成不该产出任何新制品（AD 夹具 1 条），实际 %d 条", drafts)
	}
}

// TestGenerationBlockedByFailedEvaluation：不通过的评测同样拦。
func TestGenerationBlockedByFailedEvaluation(t *testing.T) {
	f := newEvalFixture(t)
	rec := seedPassingEvaluation(t, f.log, f.unit.ID, f.c)
	// 把它改写成「分数不够」的一条（追加一条，后一条取代前一条）。
	rec.Passed = false
	rec.Reasons = []string{domain.CodeEvaluationScoreBelow + "：总分 61.00 低于 90"}
	rec.Total, rec.TotalRaw = 61, 61
	seedEvaluationPayload(t, f.log, f.unit.ID, rec)
	res := f.gen(t)
	if res.OK || !strings.Contains(res.Detail, domain.CodeADEvaluationBlocked) {
		t.Fatalf("评测不通过时必须拦并点名 AD_EVALUATION_BLOCKED：%+v", res)
	}
}

// TestGenerationBlockedByStaleEvaluation：评测失效（AD 内容改了）同样拦，并点名 EVAL_STALE_AD。
func TestGenerationBlockedByStaleEvaluation(t *testing.T) {
	f := newEvalFixture(t)
	seedPassingEvaluation(t, f.log, f.unit.ID, f.c)
	// 再落一版内容不同的 AD：结构与评测绑定的摘要对不上。
	changed := f.c
	changed.Requirements = append([]domain.ADRequirement{}, f.c.Requirements...)
	changed.Requirements[0].Title = "承包商提交完工申请（含分包）"
	if _, err := f.log.Append(context.Background(), f.unit.ID, store.FactArtifactDrafted, "x-architect",
		domain.Version{T: domain.AD, V: "1.0.3", At: "12-18 12:00", By: "x-architect", Source: "生成",
			St: domain.StDraft, MD: "# 技术设计\n\n改过\n", Structured: &changed}); err != nil {
		t.Fatal(err)
	}
	res := f.gen(t)
	if res.OK || !strings.Contains(res.Detail, domain.CodeADEvaluationStale) ||
		!strings.Contains(res.Detail, domain.CodeEvaluationStaleAD) {
		t.Fatalf("评测失效时必须拦并点名 AD_EVALUATION_STALE / EVAL_STALE_AD：%+v", res)
	}
}

// TestGenerationPassesWithPassingEvaluation：补一条通过的评测后放行。
func TestGenerationPassesWithPassingEvaluation(t *testing.T) {
	f := newEvalFixture(t)
	rec := seedPassingEvaluation(t, f.log, f.unit.ID, f.c)
	if !rec.Passed {
		t.Fatalf("夹具评测应当通过：%v", rec.Reasons)
	}
	res := f.gen(t)
	if !res.OK {
		t.Fatalf("有通过且未失效的评测时应放行：%+v", res)
	}
	hasAT := false
	facts, err := f.log.Load(context.Background(), f.unit.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Type != store.FactArtifactDrafted {
			continue
		}
		var v domain.Version
		if err := json.Unmarshal(fact.Payload, &v); err == nil && v.T == domain.AT {
			hasAT = true
		}
	}
	if !hasAT {
		t.Fatal("放行后应落一版 AT")
	}
}

// TestGenerationLegacyUnitNotRequiredEvaluation：旧五块契约不新增评测要求（迁移口径）。
func TestGenerationLegacyUnitNotRequiredEvaluation(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := context.Background()
	log := store.New(dapr.New(ds.URL), "fake")
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": "legacy-unit", "name": "旧单元", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(ctx, "legacy-unit"); err != nil {
		t.Fatal(err)
	}
	legacy := domain.ADContract{
		Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-18 10:00", ExtractedFrom: "1.0.2",
		APIs: []domain.ADAPI{{Method: "GET", Path: "/api/accept", Response: "id"}},
	}
	if _, err := log.Append(ctx, "legacy-unit", store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.2", At: "12-18 10:00", By: "x-architect", Source: "生成", St: domain.StDraft,
		MD: "# 技术设计\n\n`GET /api/accept`\n", Structured: &legacy,
	}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: &atRecordingExecutor{}}}
	unit := wf.UnitInfo{ID: "legacy-unit", Name: "旧单元", Kind: "pbc"}
	res, err := acts.GenArtifacts(ctx, wf.StepInput{
		Input: wf.Input{ItemID: "US-01", PBC: "legacy-unit", Title: "列表", Type: "new", Unit: &unit},
		Step:  0, OpID: "op/legacy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Detail, domain.CodeADEvaluationRequired) {
		t.Fatalf("旧五块契约不该要求评测：%+v", res)
	}
}
