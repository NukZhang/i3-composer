package bff

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestDesignRunCrossProjectDeterministicReuseAndForceRegenerate(t *testing.T) {
	h := newHarness(t)
	brdText := domain.BRDStandardTemplateMarkdown("确定性实测平台")
	projA := newBRDProject(t, h, "确定性项目 A")
	verA := aiDraftConfirmedBRD(t, h, projA, brdText)
	h.bff.WorkerModel = (&aiDraftLLM{reply: `{"domains":[]}`}).start(t)

	// 1. 项目 A 发起首次设计运行，走真实工作流调度。
	resp, outA := h.do(t, http.MethodPost, "/api/projects/"+projA+"/design/runs",
		map[string]any{"brdVersion": verA, "scope": "system"}, RolePA)
	if resp.StatusCode != http.StatusAccepted || outA["started"] != true {
		t.Fatalf("项目 A 首次发起应受理：%d %v", resp.StatusCode, outA)
	}
	runA, _ := outA["runId"].(string)
	if outA["reused"] == true {
		t.Fatalf("首次运行不应命中复用：%v", outA)
	}

	// 模拟项目 A 完成 A-F 阶段并落账（包含最终验证过的 ADContract）。
	ctx := t.Context()
	log := h.bff.sharedLog()
	finalDesign := domain.StampADSchemaVersion(domain.ADContract{
		Requirements: []domain.ADRequirement{{ID: "REQ-001", Title: "基础档案", Text: "维护基础档案"}},
		PBCs: []domain.ADPBC{
			{ID: "PBC-001", Name: "基础主数据域", Responsibility: "核心档案管理", ContextID: "CTX-001"},
			{ID: "PBC-002", Name: "核心业务域", Responsibility: "业务单据流转", ContextID: "CTX-002"},
		},
		APIs: []domain.ADAPI{
			{ID: "API-001", Method: "GET", Path: "/api/v1/archives", Direction: domain.ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", Request: "q", Response: "items"},
		},
	})
	for _, stage := range domain.ADDesignStageOrder() {
		spec, _ := domain.ADDesignStageSpecOf(stage)
		cp := finalDesign
		if _, err := log.Append(ctx, store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
			domain.ADDesignStageFact{
				RunID: runA, ProjectID: projA, Stage: stage, State: "finished",
				PromptVersion: spec.PromptVersion, SchemaID: spec.OutputSchema,
				SkillVersion: domain.ArchitectSkillVersion, SkillDigest: domain.ArchitectSkillDigest,
				Model: h.bff.designModelName(), Tokens: 100, Design: &cp,
			}); err != nil {
			t.Fatal(err)
		}
	}
	finishDesignRunAs(t, h, projA, runA, domain.ADDesignStateDone)

	// 2. 项目 B 上传完全相同的 BRD，发起设计运行 -> 命中输入指纹确定性复用，0 次 Dapr 工作流启动。
	projB := newBRDProject(t, h, "确定性项目 B")
	verB := aiDraftConfirmedBRD(t, h, projB, brdText)
	instancesBefore := len(designInstances(t, h))

	resp, outB := h.do(t, http.MethodPost, "/api/projects/"+projB+"/design/runs",
		map[string]any{"brdVersion": verB, "scope": "system"}, RolePA)
	if resp.StatusCode != http.StatusAccepted || outB["started"] != true {
		t.Fatalf("项目 B 确定性复用应返回 202 started=true：%d %v", resp.StatusCode, outB)
	}
	if outB["reused"] != true || outB["reusedFromRunId"] != runA {
		t.Fatalf("项目 B 应命中确定性复用并指向 %s，实得：%v", runA, outB)
	}
	if after := len(designInstances(t, h)); after != instancesBefore {
		t.Fatalf("确定性复用不应调度新的 Dapr 工作流实例：%d -> %d", instancesBefore, after)
	}

	// 读取项目 B 运行视图与快照，核对与项目 A 的 Design 逐字节一致且带审计来源。
	runB, _ := outB["runId"].(string)
	facts, err := log.Load(ctx, store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	runsA, _ := store.ProjectADDesignRuns(facts, projA)
	runsB, _ := store.ProjectADDesignRuns(facts, projB)
	viewA := runsA.ADDesignRunOf(runA)
	viewB := runsB.ADDesignRunOf(runB)
	if viewB == nil || viewB.State != domain.ADDesignStateDone || viewB.Run.ReusedFromRunID != runA {
		t.Fatalf("项目 B 运行状态与复用审计字段异常：%+v", viewB)
	}
	ja, _ := json.Marshal(viewA.Design)
	jb, _ := json.Marshal(viewB.Design)
	if string(ja) != string(jb) {
		t.Fatalf("复用后项目 B 的设计快照应与项目 A 逐字节一致：\nA=%s\nB=%s", ja, jb)
	}
	snapsB, err := store.ADDesignStageSnapshots(facts, runB)
	if err != nil || len(snapsB.Stages) != 6 {
		t.Fatalf("复用后的运行也应保留 6 个阶段快照供差异预览：err=%v count=%d", err, len(snapsB.Stages))
	}

	// 总览接口应暴露 deterministicReuse=true 与 reusedFromRunId。
	resp, ovB := h.do(t, http.MethodGet, "/api/projects/"+projB+"/ad-overview", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取项目 B 总览失败：%d %v", resp.StatusCode, ovB)
	}
	drB, _ := ovB["designRun"].(map[string]any)
	if drB["deterministicReuse"] != true || drB["reusedFromRunId"] != runA {
		t.Fatalf("项目 B 总览 designRun 应暴露复用来源：%v", drB)
	}

	// 3. 项目 C 传 forceRegenerate=true -> 跳过指纹复用，真实调度新工作流实例。
	projC := newBRDProject(t, h, "强制重跑项目 C")
	verC := aiDraftConfirmedBRD(t, h, projC, brdText)
	resp, outC := h.do(t, http.MethodPost, "/api/projects/"+projC+"/design/runs",
		map[string]any{"brdVersion": verC, "scope": "system", "forceRegenerate": true}, RolePA)
	if resp.StatusCode != http.StatusAccepted || outC["started"] != true {
		t.Fatalf("项目 C forceRegenerate 应受理：%d %v", resp.StatusCode, outC)
	}
	if outC["reused"] == true {
		t.Fatalf("forceRegenerate=true 不应复用缓存：%v", outC)
	}
	if len(designInstances(t, h)) != instancesBefore+1 {
		t.Fatalf("forceRegenerate=true 必须调度新工作流实例")
	}

	// 4. 项目 A（已 done）传 forceRegenerate=true -> 分配新运行号并调度新实例，不覆盖旧运行。
	resp, outAFresh := h.do(t, http.MethodPost, "/api/projects/"+projA+"/design/runs",
		map[string]any{"brdVersion": verA, "scope": "system", "forceRegenerate": true}, RolePA)
	if resp.StatusCode != http.StatusAccepted || outAFresh["started"] != true {
		t.Fatalf("已 done 项目显式 forceRegenerate 应受理新运行：%d %v", resp.StatusCode, outAFresh)
	}
	if outAFresh["runId"] == runA {
		t.Fatalf("强制重跑应分配新运行号而不是覆写旧运行 %s", runA)
	}
	if len(designInstances(t, h)) != instancesBefore+2 {
		t.Fatalf("同项目强制重跑必须调度新工作流实例")
	}
}

func TestDesignStageSeedDeterministic(t *testing.T) {
	s1 := designStageSeed("sha256:aaa", "system", "B", 0, 1, "b-2026-12-23-1")
	s2 := designStageSeed("sha256:aaa", "system", "B", 0, 1, "b-2026-12-23-1")
	s3 := designStageSeed("sha256:aaa", "system", "D", 0, 1, "d-2026-12-23-1")
	if s1 != s2 || s1 < 0 {
		t.Fatalf("相同输入应算出相同非负 seed：%d vs %d", s1, s2)
	}
	if s1 == s3 {
		t.Fatalf("不同阶段 seed 应区分：%d vs %d", s1, s3)
	}
}
