package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 评测案例登记事实与重放（Gitee #IL48ZS T13）。
//
// 一条事实，只追加：
//
//	ad.eval.case.registered  案例登记：类别、来源、BRD 版本与摘要、封存断言、是否用过、环境证据
//
// 与评测、反查、授权同一本账（单元自己的账）：案例说的是「这一本账里的这一轮评的是
// 哪份输入」，它必须和评测记录落在同一条哈希链上，「这一轮用的案例当时是什么样」
// 才自洽。
//
// 重新登记同一 ID 就是再追加一条（案例版本 +1），旧登记不删、不改写，仍可读：
// 例如后来才发现一份案例已被用于调优，追加一条 Tuned=true 的登记，历史那一版的
// 「当时不知道」也照样查得到。
//
// 旧账本没有这条事实时：View 的形状一个字段都不加（案例投影是非导出字段 adCases，
// 随 Project 一起算、不进 JSON），旧账本重放字节不变；案例视图是一份空登记。
//
// 与评测投影的分工：本文件只回答「按账本顺序登记过哪些案例」。取哪一个版本作当前
// 登记、案例是否已用过（Tuned）由 BFF 读设计运行与评测记录现算——那要跨账本读
// 项目的 BRD 与运行记录，不属于单元账本的投影。

// FactADEvalCaseRegistered 记一条案例登记。
const FactADEvalCaseRegistered = "ad.eval.case.registered"

// ADEvalCaseView 是一本账上某个单元的案例登记重放结果。
type ADEvalCaseView struct {
	Unit string `json:"unit"`
	Seq  int    `json:"seq"`
	// Records 是全部登记（账本顺序，最新登记在最后）。
	Records []domain.ADEvalCase `json:"records"`
	// Latest 是账本顺序的最后一条；没有时为 nil。
	Latest *domain.ADEvalCase `json:"latest,omitempty"`
}

// ProjectADEvalCases 重放一本账上的案例登记。
//
// unit 非空时核对载荷里的单元与本账是否一致：对不上说明账本被写错了，如实报错而
// 不是把登记归到错的单元名下（与评测、授权、反查重放同一口径）。
func ProjectADEvalCases(facts []Fact, unit string) (*ADEvalCaseView, error) {
	unit = strings.TrimSpace(unit)
	v := &ADEvalCaseView{Unit: unit, Records: []domain.ADEvalCase{}}
	for _, f := range facts {
		if err := applyADEvalCaseFact(v, f); err != nil {
			return nil, err
		}
	}
	finalizeADEvalCase(v, len(facts))
	return v, nil
}

func applyADEvalCaseFact(v *ADEvalCaseView, f Fact) error {
	unit := v.Unit
	if f.Type != FactADEvalCaseRegistered {
		return nil
	}
	var c domain.ADEvalCase
	if err := json.Unmarshal(f.Payload, &c); err != nil {
		return fmt.Errorf("重放 %s 失败：%w", f, err)
	}
	if unit != "" && strings.TrimSpace(c.Unit) != "" && strings.TrimSpace(c.Unit) != unit {
		return fmt.Errorf("重放 %s 失败：案例载荷的单元 %q 与本账 %q 不一致", f, c.Unit, unit)
	}
	if c.Unit == "" {
		c.Unit = unit
	}
	v.Records = append(v.Records, c)
	return nil
}

func finalizeADEvalCase(v *ADEvalCaseView, seq int) {
	v.Seq = seq

	if len(v.Records) > 0 {
		last := v.Records[len(v.Records)-1]
		v.Latest = &last
	}
}

// Writes 是这本账上的案例登记写次数。
//
// 用作案例视图 ETag 的一段：登记不产生新 AD 版本，只有它能区分「登记前」与「登记后」。
func (v *ADEvalCaseView) Writes() int {
	if v == nil {
		return 0
	}
	return len(v.Records)
}

// LatestByID 取某个案例 ID 的最近一次登记（按账本顺序），没有时返回 nil。
//
// 为什么不把「每个 ID 最新一版」做成投影字段：BFF 要按 ID 找登记（评测带 caseId 时），
// 而投影只回答「有哪几条」；多一个派生字段就多一份与账本顺序耦合的结论。
func (v *ADEvalCaseView) LatestByID(id string) *domain.ADEvalCase {
	id = strings.TrimSpace(id)
	if v == nil || id == "" {
		return nil
	}
	for i := len(v.Records) - 1; i >= 0; i-- {
		if strings.TrimSpace(v.Records[i].ID) == id {
			c := v.Records[i]
			return &c
		}
	}
	return nil
}

// Version 是某个案例 ID 的登记版本（第几次登记，从 1 起）。没有登记时返回 0。
func (v *ADEvalCaseView) Version(id string) int {
	id = strings.TrimSpace(id)
	if v == nil || id == "" {
		return 0
	}
	n := 0
	for _, c := range v.Records {
		if strings.TrimSpace(c.ID) == id {
			n++
		}
	}
	return n
}

// ADEvalCaseFacts 是给单元账本用的便捷读法：读整本账再重放案例登记。
func (s *Store) ADEvalCaseFacts(ctx context.Context, unit string) (*ADEvalCaseView, error) {
	facts, err := s.Load(ctx, unit)
	if err != nil {
		return nil, err
	}
	return ProjectADEvalCases(facts, unit)
}
