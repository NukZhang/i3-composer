package wf_test

import (
	"context"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 构建前的评测前置（Gitee #IL48ZS T11）。
//
// 这一组钉住两件事：
//   - v2 设计没有评测、评测不通过、评测已失效，生成都停在授权闸之后、一个制品都不产出；
//   - 补一条通过且与当前内容一致的评测之后，同一次生成照常产出。
//
// 为什么放在 wf：入口在这里（GenArtifacts / 收敛），BFF 只在受理时提前拦一次，
// 执行侧与 pipeline 各按同一份领域函数再判。任何一处漏判，这里都会红。

// passingJudgments 给全部 review 项填「通过」——程序项不吃判断，服务端自己跑。
//
// 夹具契约（atConfirmedContract）的 program 项只有 TST-03（追溯表缺 resources 列）
// 会 fail，分数 98.75、零阻断；这里不改契约去凑分，只证明「通过的评测可以放行」。
func passingJudgments() []domain.ADEvaluationJudgment {
	out := []domain.ADEvaluationJudgment{}
	for _, c := range domain.ADEvaluationChecks() {
		if c.Mode != domain.ADEvaluationModeReview {
			continue
		}
		out = append(out, domain.ADEvaluationJudgment{CheckID: c.ID, Verdict: domain.ADEvaluationPass, Reason: "评审通过"})
	}
	return out
}

// buildPassingEvaluation 造一条「按给定契约与绑定算出来」的评测记录。
func buildPassingEvaluation(unit string, c domain.ADContract, binding domain.ADEvaluationBinding) domain.ADEvaluation {
	rec := domain.BuildADEvaluation(unit, c, binding,
		domain.ADEvaluationReviewer{Name: "评审人", Seat: "SA", At: "12-18 11:00", Signed: true},
		passingJudgments(), domain.ADEvaluationContext{RegistryKnown: true})
	rec.CaseID = "case-001"
	rec.ID = domain.ADEvaluationID(unit, 0)
	rec.At = "12-18 11:00"
	return rec
}

// seedPassingEvaluation 按账本当前状态落一条通过的评测事实。
//
// 绑定摘要用 Activity 自己那套口径算（Authorization 用当前有效授权）：
// 这样这条例评测与被测的生成闸读的是同一份输入，失效判定才有意义。
func seedPassingEvaluation(t *testing.T, log *store.Store, unit string, c domain.ADContract) domain.ADEvaluation {
	t.Helper()
	ctx := context.Background()
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	av := v.ADAuthorizations()
	auth := domain.ADAuthorizationOf(unit, v.Versions[domain.AD], av.Grants, av.Revokes)
	binding := domain.NewADEvaluationBinding(c, domain.Latest(v.Versions, domain.AD),
		domain.Latest(v.Versions, domain.AT), "", "", &auth)
	rec := buildPassingEvaluation(unit, c, binding)
	if _, err := log.Append(ctx, unit, store.FactADEvaluationRecorded, "SA", rec,
		store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}
	return rec
}

// loadEvaluations 读账本上的评测记录。
func loadEvaluations(t *testing.T, log *store.Store, unit string) []domain.ADEvaluation {
	t.Helper()
	facts, err := log.Load(context.Background(), unit)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.ProjectADEvaluations(facts, unit)
	if err != nil {
		t.Fatal(err)
	}
	return view.Records
}

// seedEvaluationPayload 把一条评测按原样落账（用于造「不通过 / 摘要过期」的夹具）。
func seedEvaluationPayload(t *testing.T, log *store.Store, unit string, rec domain.ADEvaluation) {
	t.Helper()
	facts, err := log.Load(context.Background(), unit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(context.Background(), unit, store.FactADEvaluationRecorded, "SA", rec,
		store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}
}
