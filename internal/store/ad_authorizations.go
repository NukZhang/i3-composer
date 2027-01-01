package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 授权事实与重放（Gitee #IL48ZS T6 / 阶段 P6）。
//
// 两条事实，只追加：
//   - ad.authorization.granted  授权：单元、AD 版本、内容摘要、范围、人、时间、模型与规范版本
//   - ad.authorization.revoked  撤销：指向 GrantID，带 who/when/reason 与是否自动
//
// 为什么事实落在单元自己的账本上（与 AD 版本线同一本）：授权说的是「这一本账里的
// 这一版 AD 可以拿去构建」。分开记到另一本账上，重放时就要跨账拼，而「同一单元
// 的两个事实在不在同一条链上」是审计能不能自洽的前提。
//
// 旧账本没有这两条事实：Project 不读它们，重放结果与字节都不变。授权视图单独
// 由 ProjectADAuthorizations 重放，不改 View 的形状——View 会被整份序列化，
// 多一个字段就多一份兼容负担。

// 授权事实类型。与其它事实同一口径：只增不改，命名用点分名词。
const (
	// FactADAuthorizationGranted 记一条授权：单元、AD 版本、内容摘要、范围、人、时间、
	// 设计运行用的模型与规范版本。
	FactADAuthorizationGranted = "ad.authorization.granted"
	// FactADAuthorizationRevoked 记一条撤销：指向被撤销的 GrantID，带 who/when/reason
	// 与「是否因编辑自动撤销」。撤销事实不改写原授权事实。
	FactADAuthorizationRevoked = "ad.authorization.revoked"
)

// ADAuthorizationView 是一本账上某个单元的授权重放结果。
type ADAuthorizationView struct {
	Unit    string                             `json:"unit"`
	Seq     int                                `json:"seq"`
	Grants  []domain.ADAuthorization           `json:"grants"`
	Revokes []domain.ADAuthorizationRevocation `json:"revocations"`
	// Current 是当前有效授权；没有则为 nil。
	Current *domain.ADAuthorization `json:"current,omitempty"`
	// History 是授权与撤销拼起来的审计视图（被撤销的也在，带标记）。
	History []domain.ADAuthorizationRecord `json:"history,omitempty"`
}

// ProjectADAuthorizations 重放一本账上的授权事实。
//
// unit 非空时只读该单元（单元账本本来就只有它，传空也行；显式给便于核对载荷里的
// unit 与本账是否一致——对不上说明账本被写错了，跳过而不是猜）。
func ProjectADAuthorizations(facts []Fact, unit string) (*ADAuthorizationView, error) {
	unit = strings.TrimSpace(unit)
	v := &ADAuthorizationView{Unit: unit, Grants: []domain.ADAuthorization{}, Revokes: []domain.ADAuthorizationRevocation{}}
	for _, f := range facts {
		if err := applyADAuthorizationFact(v, f); err != nil {
			return nil, err
		}
	}
	finalizeADAuthorization(v, len(facts))
	return v, nil
}

func applyADAuthorizationFact(v *ADAuthorizationView, f Fact) error {
	unit := v.Unit
	switch f.Type {
	case FactADAuthorizationGranted:
		var g domain.ADAuthorization
		if err := json.Unmarshal(f.Payload, &g); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if unit != "" && strings.TrimSpace(g.Unit) != "" && strings.TrimSpace(g.Unit) != unit {
			// 载荷说的单元与本账不一致：这条事实不属于这个单元，读它会把授权张冠李戴。
			return fmt.Errorf("重放 %s 失败：授权载荷的单元 %q 与本账 %q 不一致", f, g.Unit, unit)
		}
		if g.Unit == "" {
			g.Unit = unit
		}
		v.Grants = append(v.Grants, g)
	case FactADAuthorizationRevoked:
		var r domain.ADAuthorizationRevocation
		if err := json.Unmarshal(f.Payload, &r); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if unit != "" && strings.TrimSpace(r.Unit) != "" && strings.TrimSpace(r.Unit) != unit {
			return fmt.Errorf("重放 %s 失败：撤销载荷的单元 %q 与本账 %q 不一致", f, r.Unit, unit)
		}
		if r.Unit == "" {
			r.Unit = unit
		}
		v.Revokes = append(v.Revokes, r)
	}
	return nil
}

func finalizeADAuthorization(v *ADAuthorizationView, seq int) {
	v.Seq = seq
	v.Current = nil
	if cur, ok := domain.EffectiveADAuthorization(v.Grants, v.Revokes); ok {
		v.Current = &cur
	}
	v.History = domain.ADAuthorizationHistory(v.Grants, v.Revokes)
}

// Writes 是这本账上的授权写次数（授权 + 撤销事实数）。
//
// 用作 ETag 的第三段：授权不产生新 AD 版本，只有它能区分「授权前」与「授权后」。
func (v *ADAuthorizationView) Writes() int {
	if v == nil {
		return 0
	}
	return len(v.Grants) + len(v.Revokes)
}

// ADAuthorizationFacts 是给单元账本用的便捷读法：读整本账再重放授权。
func (s *Store) ADAuthorizationFacts(ctx context.Context, unit string) (*ADAuthorizationView, error) {
	facts, err := s.Load(ctx, unit)
	if err != nil {
		return nil, err
	}
	return ProjectADAuthorizations(facts, unit)
}
