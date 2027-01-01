package wf

import (
	"context"
	"errors"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"reflect"
	"testing"
)

type backlogFixtureModel struct {
	fail  bool
	calls int
}

func (*backlogFixtureModel) ModelName() string { return "fixture" }
func (m *backlogFixtureModel) GeneratePlan(_ context.Context, _, _ string, src []domain.BacklogSource) (domain.BacklogAIResult[domain.BacklogPlan], error) {
	m.calls++
	r := domain.BacklogAIResult[domain.BacklogPlan]{Tokens: 12, Model: m.ModelName()}
	if m.fail {
		return r, errors.New("secret")
	}
	p := src[0]
	r.Output.Stories = []domain.BacklogStory{{ID: "US-01", Title: "挂接设备", Role: "管理员", Capability: "挂接", Value: "定位", ADRefs: []string{"T"}, DataScope: []string{"asset_device"}, Sources: []domain.BacklogSourceRef{{Kind: p.Kind, Version: p.Version, Digest: p.Digest, SourceSeq: 1, StartLine: 1, EndLine: 1}}}}
	r.Output.Tasks = []domain.BacklogTask{{ID: "T1", Title: "实现挂接", StoryID: "US-01"}}
	return r, nil
}
func (m *backlogFixtureModel) GenerateChecks(context.Context, string, string, []domain.BacklogSource, domain.BacklogPlan) (domain.BacklogAIResult[domain.BacklogChecks], error) {
	m.calls++
	return domain.BacklogAIResult[domain.BacklogChecks]{Tokens: 7, Output: domain.BacklogChecks{Tests: []domain.BacklogTest{{ID: "AT", StoryIDs: []string{"US-01"}, Given: "设备", When: "挂接", Then: "成功"}}}}, nil
}
func TestBacklogGenerationAI(t *testing.T) {
	src := []domain.BacklogSource{{Kind: "prd", Version: "1", Format: "markdown", SourceSeq: 1}, {Kind: "ad", Version: "1", Format: "markdown", SourceSeq: 2, Text: "设备", Digest: artifacts.DigestOf([]byte("设备")), StructuredAD: &domain.ADContract{SchemaVersion: 2, Tables: []domain.ADTable{{ID: "T", Name: "asset_device"}}}}}
	set := func(text string) { src[0].Text = text; src[0].Digest = artifacts.DigestOf([]byte(text)) }
	set("设备必须绑定空间")
	m := &backlogFixtureModel{}
	a := Activities{D: Deps{BacklogSources: func(context.Context, *store.Store, store.BacklogGenerationRequest) ([]domain.BacklogSource, error) {
		return src, nil
	}}}
	in := BacklogGenerationInput{}
	legacy, err := domain.GenerateBacklogPlan(src)
	if err != nil {
		t.Fatal(err)
	}
	checkLegacy := func() {
		t.Helper()
		got, err := a.planBacklog(t.Context(), in)
		if err != nil || !reflect.DeepEqual(got, legacy) {
			t.Fatal(got, err)
		}
	}
	checkLegacy()
	a.D.BacklogModel = m
	in.Request.Mode = "deterministic"
	checkLegacy()
	in.Request.Mode = ""
	p, err := a.planBacklog(t.Context(), in)
	if err != nil || p.GenerationMode != "llm" || p.Stories[0].Model != "fixture" {
		t.Fatal(p, err)
	}
	c, err := a.checkBacklog(t.Context(), backlogChecksInput{in, p})
	if err != nil || domain.AssembleBacklogDraft(p, c).Tokens != 19 || m.calls != 2 {
		t.Fatal(c, err, m.calls)
	}
	m.fail = true
	if _, err = a.planBacklog(t.Context(), in); err == nil {
		t.Fatal("无可回退的模板")
	}
	set("## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。\n- Task: 校验领料单")
	p, err = a.planBacklog(t.Context(), in)
	if err != nil || p.GenerationMode != "deterministic" || p.Model != "" || p.FallbackReason == "" || p.Tokens != 12 {
		t.Fatal(p, err)
	}
}
