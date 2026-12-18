package domain

import (
	"fmt"
	"strings"
)

// 人工确认字段保护（Gitee #IL48ZS T5）。
//
// 三件事写在这里，别处不要各写一份：
//   - 确认新的设计对象时由服务端盖章（who/when），请求体自称的确认不被采信；
//   - 内容没变的已确认对象原样保留原来的 Version/By/At，不重新盖章；
//   - 撤销确认是一个明确动作，必须留下 who/when/reason，撤销之后该对象不再受保护。
//
// 「受保护」的判定在 ad_design_gates.go（CONFIRMED_OBJECT_CHANGED）；这里只提供
// 「怎么确认」「怎么撤销」两种变换，都是纯函数：不读时钟、不写账本。

// StampADConfirmedObjects 给已确认但缺盖章的对象补上 who/when。
//
// 只补缺的：已经有 ConfirmedBy/ConfirmedAt 的对象不被重新盖章（它们是更早那次
// 确认的真实记录）。DecisionStatus 保持调用方给的值——这个函数不负责「把对象
// 变成已确认」，那要人点名（ConfirmADDesignObjects）。
func StampADConfirmedObjects(c ADContract, by, at string) ADContract {
	out := adCloneContract(c)
	for _, o := range adDesignObjects(&out) {
		if o.Meta == nil || o.Meta.DecisionStatus != ADDecisionConfirmed {
			continue
		}
		if strings.TrimSpace(o.Meta.ConfirmedBy) == "" {
			o.Meta.ConfirmedBy = by
		}
		if strings.TrimSpace(o.Meta.ConfirmedAt) == "" {
			o.Meta.ConfirmedAt = at
		}
	}
	return out
}

// ADConfirmObjectResult 是对象级确认的结果。
type ADConfirmObjectResult struct {
	Design ADContract
	Issues []DesignIssue
	// Stamped 是这次真正被确认的对象 ID（稳定排序）。
	Stamped []string
}

// ConfirmADDesignObjects 是对象级确认：把点名的对象标成已确认并盖章。
//
// 为什么需要显式点名而不是「确认整份时顺手把所有对象标成已确认」：确认一版设计
// 不等于确认其中每一个 PBC 边界。对象级确认是人的判断，必须点名到 ID。
// 未点名的对象保持不变（包括已经确认过的）。
func ConfirmADDesignObjects(c ADContract, ids []string, by, at string) ADConfirmObjectResult {
	res := ADConfirmObjectResult{Design: c, Issues: []DesignIssue{}, Stamped: []string{}}
	if strings.TrimSpace(by) == "" || strings.TrimSpace(at) == "" {
		res.Issues = append(res.Issues, DesignIssue{
			Code: CodeConfirmRevokeIncomplete, Path: "confirmation", Severity: ADSeverityBlock,
			Text: "对象级确认必须记录 who/when",
			Hint: "确认是一个人的动作：不知道谁在什么时候确认的，追溯链就断了",
		})
		return res
	}
	want := map[string]bool{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	if len(want) == 0 {
		res.Issues = append(res.Issues, DesignIssue{
			Code: CodeRefTargetMissing, Path: "confirmation.objectIds", Severity: ADSeverityBlock,
			Text: "对象级确认没有点名任何对象",
			Hint: "要么点名要确认的对象 ID，要么确认整份契约（那是另一个动作）",
		})
		return res
	}
	out := adCloneContract(c)
	found := map[string]bool{}
	for _, o := range adDesignObjects(&out) {
		if o.Meta == nil || strings.TrimSpace(o.ID) == "" || !want[o.ID] {
			continue
		}
		found[o.ID] = true
		already := o.Meta.DecisionStatus == ADDecisionConfirmed &&
			strings.TrimSpace(o.Meta.ConfirmedBy) != "" && strings.TrimSpace(o.Meta.ConfirmedAt) != ""
		o.Meta.DecisionStatus = ADDecisionConfirmed
		if !already {
			o.Meta.ConfirmedBy, o.Meta.ConfirmedAt = by, at
			res.Stamped = append(res.Stamped, o.ID)
		}
	}
	for _, id := range SortedKeys(want) {
		if !found[id] {
			res.Issues = append(res.Issues, DesignIssue{
				Code: CodeRefTargetMissing, Path: "confirmation.objectIds", Severity: ADSeverityBlock,
				Text: fmt.Sprintf("确认目标 %q 在契约里不存在", id),
				Hint: "对象级确认只能点名契约里已有的对象 ID", Refs: idRef(id),
			})
		}
	}
	res.Design = out
	return res
}

// Text 是给人看的一行撤销记录。
func (r ADConfirmRevocation) Text() string {
	scope := "整份设计"
	if len(r.ObjectIDs) > 0 {
		scope = strings.Join(r.ObjectIDs, "、")
	}
	return fmt.Sprintf("撤销确认（%s）：%s 于 %s，原因：%s", scope, r.By, r.At, r.Reason)
}
