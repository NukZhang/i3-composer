package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 设计独立评测事实与重放（Gitee #IL48ZS T11 / 阶段 P10）。
//
// 一条事实，只追加：
//
//	ad.evaluation.recorded  评测：完整记录（绑定摘要、逐项结论、八维得分、阻断、评审人）
//
// 为什么与授权同一本账（单元自己的账）：评测说的是「这一本账里的这一版 AD 拿不拿去
// 构建」，它与授权、AD 版本线必须落在同一条哈希链上，审计才自洽。
//
// 重评就是再追加一条：旧记录不删、不改写，仍可读、可比较。投影只回答「按账本顺序
// 有哪几条」，取哪一条由 domain.ADEvaluationBuildGate 决定（最后一条）——本文件
// 不另写一套「最新一条」的判定。
//
// 旧账本没有这条事实时有两点保持原样：View 的形状一个字段都不加（评测投影是非导出
// 字段 adEvals，随 Project 一起算、不进 JSON），旧账本重放字节不变；评测视图是一份
// 空历史，构建前置据此判「没有评测」——这对 schemaVersion<2 的旧单元不适用
// （domain.ADEvaluationRequired 的口径）。

// FactADEvaluationRecorded 记一条评测。
const FactADEvaluationRecorded = "ad.evaluation.recorded"

// ADEvaluationView 是一本账上某个单元的评测重放结果。
type ADEvaluationView struct {
	Unit    string                `json:"unit"`
	Seq     int                   `json:"seq"`
	Records []domain.ADEvaluation `json:"records"`
	// Latest 是账本顺序的最后一条；没有时为 nil。
	Latest *domain.ADEvaluation `json:"latest,omitempty"`
}

// ProjectADEvaluations 重放一本账上的评测事实。
//
// unit 非空时核对载荷里的单元与本账是否一致：对不上说明账本被写错了，
// 如实报错而不是把记录归到错的单元名下（与授权重放同一口径）。
func ProjectADEvaluations(facts []Fact, unit string) (*ADEvaluationView, error) {
	unit = strings.TrimSpace(unit)
	v := &ADEvaluationView{Unit: unit, Records: []domain.ADEvaluation{}}
	for _, f := range facts {
		if err := applyADEvaluationFact(v, f); err != nil {
			return nil, err
		}
	}
	finalizeADEvaluation(v, len(facts))
	return v, nil
}

func applyADEvaluationFact(v *ADEvaluationView, f Fact) error {
	unit := v.Unit
	if f.Type != FactADEvaluationRecorded {
		return nil
	}
	var rec domain.ADEvaluation
	if err := json.Unmarshal(f.Payload, &rec); err != nil {
		return fmt.Errorf("重放 %s 失败：%w", f, err)
	}
	if unit != "" && strings.TrimSpace(rec.Unit) != "" && strings.TrimSpace(rec.Unit) != unit {
		return fmt.Errorf("重放 %s 失败：评测载荷的单元 %q 与本账 %q 不一致", f, rec.Unit, unit)
	}
	if rec.Unit == "" {
		rec.Unit = unit
	}
	v.Records = append(v.Records, rec)
	return nil
}

func finalizeADEvaluation(v *ADEvaluationView, seq int) {
	v.Seq = seq

	if len(v.Records) > 0 {
		last := v.Records[len(v.Records)-1]
		v.Latest = &last
	}
}

// Writes 是这本账上的评测写次数（评测事实数）。
//
// 用作 ETag 的第四段：评测不产生新 AD 版本，只有它能区分「评测前」与「评测后」。
func (v *ADEvaluationView) Writes() int {
	if v == nil {
		return 0
	}
	return len(v.Records)
}

// ADEvaluationFacts 是给单元账本用的便捷读法：读整本账再重放评测。
func (s *Store) ADEvaluationFacts(ctx context.Context, unit string) (*ADEvaluationView, error) {
	facts, err := s.Load(ctx, unit)
	if err != nil {
		return nil, err
	}
	return ProjectADEvaluations(facts, unit)
}
