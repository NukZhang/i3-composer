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

// 结构化 AT 落账（Gitee #IL48ZS T7）：
//   - AT 版本的 Note 写明「由结构化设计渲染（AD x）」；
//   - 正文是设计渲染出来的，编号来自契约；
//   - 没有验收场景的契约不冒充结构化渲染。

// atRecordingExecutor 记录拿到的 AT 正文，并按传入的契约返回渲染结果。
type atRecordingExecutor struct {
	stubExec
	at string
}

func (e *atRecordingExecutor) Doc(_ context.Context, in wf.GenerationInput, t domain.Artifact) (string, error) {
	if t != domain.AT {
		return "文档", nil
	}
	if in.ADContract != nil {
		md, _ := domain.RenderATFromDesign(*in.ADContract)
		e.at = md
		return md, nil
	}
	e.at = ""
	return "# 模板 AT\n", nil
}

func atConfirmedContract() domain.ADContract {
	c := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "承包商提交完工申请"}},
		Actors:        []domain.ADActor{{ID: "ACT-001", Name: "承包商"}},
		UseCases: []domain.ADUseCase{
			{ID: "UC-001", Name: "提交并验收", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}},
		},
		AcceptanceScenarios: []domain.ADAcceptanceScenario{
			{ID: "AT-001", Name: "提交后待验收", Given: "已完工", When: "承包商提交", Then: "生成验收单",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
		},
	}
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PO", "12-18 10:00"
	return c
}

// TestGenArtifactsRecordsStructuredATNote：AT 落账时 Note 写清依据哪一版 AD。
func TestGenArtifactsRecordsStructuredATNote(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := context.Background()
	log := store.New(dapr.New(ds.URL), "fake")
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": "build-accept", "name": "完工验收", "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(ctx, "build-accept"); err != nil {
		t.Fatal(err)
	}
	c := atConfirmedContract()
	c.ExtractedFrom = "1.0.2"
	if _, err := log.Append(ctx, "build-accept", store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.2", At: "12-18 10:00", By: "x-architect", Source: "生成", St: domain.StDraft,
		MD:         "# 技术设计\n\n## 接口\n\n| 方法 | 路径 | 说明 |\n|---|---|---|\n| GET | `/api/accept` | 列表 |\n",
		Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	// 口径变更（Gitee #IL48ZS T11）：v2 设计的生成多了评测前置，本用例只验 AT 的
	// 渲染来源，所以这里补一条**通过的评测事实**；它不是放宽判据——不给评测仍然被拦，
	// 那条拦截由 internal/wf/ad_evaluation_test.go 单独守。
	seedPassingEvaluation(t, log, "build-accept", c)
	exec := &atRecordingExecutor{}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	unit := wf.UnitInfo{ID: "build-accept", Name: "完工验收", Kind: "pbc"}
	in := wf.Input{ItemID: "US-01", PBC: "build-accept", Title: "提交完工申请", Type: "new", Unit: &unit}
	if _, err := acts.GenArtifacts(ctx, wf.StepInput{Input: in, Step: 0, OpID: "op/gen"}); err != nil {
		t.Fatal(err)
	}

	facts, err := log.Load(ctx, "build-accept")
	if err != nil {
		t.Fatal(err)
	}
	var at domain.Version
	for _, f := range facts {
		if f.Type != store.FactArtifactDrafted {
			continue
		}
		var v domain.Version
		if err := json.Unmarshal(f.Payload, &v); err != nil {
			t.Fatal(err)
		}
		if v.T == domain.AT {
			at = v
		}
	}
	if at.V == "" {
		t.Fatal("应落一版 AT")
	}
	if !strings.Contains(at.Note, "由结构化设计渲染") || !strings.Contains(at.Note, "1.0.2") {
		t.Fatalf("AT 的 Note 要写清来源与 AD 版本，实际 %q", at.Note)
	}
	if !strings.Contains(at.MD, "### AT-001 ") {
		t.Fatalf("AT 正文应是设计渲染出来的：\n%s", at.MD)
	}
	if exec.at != at.MD {
		t.Fatal("落账正文与生成侧渲染结果必须一致")
	}
	// 清单从同一份正文派生：条数与契约场景数一致、全是待验。
	checks := domain.ChecksFromAT(at.MD)
	if len(checks) != 1 || checks[0].ID != "AT-001" || checks[0].ST != domain.CheckTodo {
		t.Fatalf("清单必须来自同一份 AT：%+v", checks)
	}
}
