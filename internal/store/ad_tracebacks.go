package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 构建后反查事实与重放（Gitee #IL48ZS T12）。
//
// 一条事实，只追加：
//
//	ad.traceback.recorded  反查：证据矩阵（绑定摘要、代码版本与提交、行、维度结论、计数）
//
// 与评测同一本账（单元自己的账）：反查说的是「这一本账里的这一版代码，是不是那一版
// 被授权的设计」，它与授权、AD 版本线和评测记录必须落在同一条哈希链上，审计才自洽。
//
// 重查就是再追加一条：旧记录不删、不改写，仍可读、可比较。投影只回答「按账本顺序
// 有哪几条」，取哪一条由 domain.ADTracebackGate 决定（最后一条）——本文件不另写
// 一套「最新一条」的判定。
//
// 旧账本没有这条事实时：View 的形状一个字段都不加（反查投影是非导出字段 adTraces，
// 随 Project 一起算、不进 JSON），旧账本重放字节不变；反查视图是一份空历史，
// 交付闸据此判「没有反查记录」——对 schemaVersion<2 的旧单元不适用
// （domain.ADTracebackRequired 的口径与 ADEvaluationRequired 一致）。

// FactADTracebackRecorded 记一条反查。
const FactADTracebackRecorded = "ad.traceback.recorded"

// ADTracebackView 是一本账上某个单元的反查重放结果。
type ADTracebackView struct {
	Unit    string               `json:"unit"`
	Seq     int                  `json:"seq"`
	Records []domain.ADTraceback `json:"records"`
	// Latest 是账本顺序的最后一条；没有时为 nil。
	Latest *domain.ADTraceback `json:"latest,omitempty"`
}

// ProjectADTracebacks 重放一本账上的反查事实。
//
// unit 非空时核对载荷里的单元与本账是否一致：对不上说明账本被写错了，
// 如实报错而不是把记录归到错的单元名下（与评测、授权重放同一口径）。
func ProjectADTracebacks(facts []Fact, unit string) (*ADTracebackView, error) {
	unit = strings.TrimSpace(unit)
	v := &ADTracebackView{Unit: unit, Records: []domain.ADTraceback{}}
	for _, f := range facts {
		if err := applyADTracebackFact(v, f); err != nil {
			return nil, err
		}
	}
	finalizeADTraceback(v, len(facts))
	return v, nil
}

func applyADTracebackFact(v *ADTracebackView, f Fact) error {
	unit := v.Unit
	if f.Type != FactADTracebackRecorded {
		return nil
	}
	var rec domain.ADTraceback
	if err := json.Unmarshal(f.Payload, &rec); err != nil {
		return fmt.Errorf("重放 %s 失败：%w", f, err)
	}
	if unit != "" && strings.TrimSpace(rec.Unit) != "" && strings.TrimSpace(rec.Unit) != unit {
		return fmt.Errorf("重放 %s 失败：反查载荷的单元 %q 与本账 %q 不一致", f, rec.Unit, unit)
	}
	if rec.Unit == "" {
		rec.Unit = unit
	}
	v.Records = append(v.Records, rec)
	return nil
}

func finalizeADTraceback(v *ADTracebackView, seq int) {
	v.Seq = seq

	if len(v.Records) > 0 {
		last := v.Records[len(v.Records)-1]
		v.Latest = &last
	}
}

// Writes 是这本账上的反查写次数（反查事实数）。
//
// 用作 ETag 的第五段：反查不产生新 AD 版本，只有它能区分「反查前」与「反查后」。
func (v *ADTracebackView) Writes() int {
	if v == nil {
		return 0
	}
	return len(v.Records)
}

// ADTracebackFacts 是给单元账本用的便捷读法：读整本账再重放反查。
func (s *Store) ADTracebackFacts(ctx context.Context, unit string) (*ADTracebackView, error) {
	facts, err := s.Load(ctx, unit)
	if err != nil {
		return nil, err
	}
	return ProjectADTracebacks(facts, unit)
}
