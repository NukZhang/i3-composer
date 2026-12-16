package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件让模型在对话里「看得到阶段、跑得动评审」（Gitee #IL2RJD 第 2、3 段）。
//
// 两条硬约束：
//   - 阶段进度与评审结论只读既有投影：get_unit_state 的每项与 get_item_detail 的 stages
//     都来自页面同一份 buildItemGuidance（五步状态由 domain.ItemStages 与同一批判据算出）。
//     这里不按 run / st 硬映射成阶段——判不出来就写 unknown 加原因（domain 的诚实口径）。
//   - review_item 等价于 trigger_item_ai_step(step=review)：同一个 assist 入口、同一套
//     权限与落账，只在返回里把结论与阻断项摊开；拿不到结构化结论就如实回原始结论文本。

// superAgentStageRow 是五步里的一步：给模型看的状态、一句话说明与判不了的地方。
type superAgentStageRow struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Index   int      `json:"index"`
	Status  string   `json:"status"`
	Summary string   `json:"summary,omitempty"`
	Unknown []string `json:"unknown,omitempty"`
}

// superAgentStages 把 domain 的五步投影折成紧凑行；顺序与名字都来自 domain.ItemStages。
func superAgentStages(pipeline []domain.ItemGuidanceStage) []superAgentStageRow {
	if len(pipeline) == 0 {
		return nil
	}
	out := make([]superAgentStageRow, 0, len(pipeline))
	for _, st := range pipeline {
		out = append(out, superAgentStageRow{
			Key: st.Key, Label: st.Label, Index: st.Index,
			Status: st.Status, Summary: st.Summary, Unknown: st.Unknown,
		})
	}
	return out
}

// superAgentCurrentStage 从五步投影里判「当前卡在哪一步」。
//
// 判据只有投影里的 status：done / skipped 视为已经走过，第一个 waiting / running /
// blocked / pending 就是当前这一步；全部走完则落在最后一步（Verify）。
// 不跑代码链路的项（非 Story、没有机器步骤）与投影缺失的项一律返回 unknown 与原因，
// 不挑一个默认阶段冒充——这和 domain.ItemStageBlock 的 HasWorkflow 判据同一条口径。
func superAgentCurrentStage(pipeline []superAgentStageRow, hasWorkflow bool) (key, label, reason string) {
	if !hasWorkflow {
		return stageKeyUnknown, "", "这类项不跑代码链路，五步阶段不适用"
	}
	if len(pipeline) == 0 {
		return stageKeyUnknown, "", "没有五步阶段投影，判不了当前阶段"
	}
	for _, st := range pipeline {
		switch st.Status {
		case "done", "skipped":
			continue
		}
		if st.Key == "" {
			return stageKeyUnknown, "", "阶段投影缺少阶段键，判不了当前阶段"
		}
		return st.Key, st.Label, ""
	}
	last := pipeline[len(pipeline)-1]
	if last.Key == "" {
		return stageKeyUnknown, "", "阶段投影缺少阶段键，判不了当前阶段"
	}
	return last.Key, last.Label, ""
}

// superAgentHasWorkflow 与 domain 的判据一致：只有带机器步骤的 Story 才走五步链路。
func superAgentHasWorkflow(it *store.Item) bool {
	return it != nil && it.Kind == "Story" && len(it.Steps) > 0
}

// superAgentGuidance 从 GET /api/items/{id} 的响应里取出 guidance（页面详情同源）。
func superAgentGuidance(detail map[string]any) (domain.ItemGuidance, bool) {
	raw, ok := detail["guidance"]
	if !ok {
		return domain.ItemGuidance{}, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return domain.ItemGuidance{}, false
	}
	var g domain.ItemGuidance
	if err := json.Unmarshal(b, &g); err != nil {
		return domain.ItemGuidance{}, false
	}
	return g, true
}

// superAgentVerifyReviewBlock 复用打 tag 前那条闸的同一判据（domain.VerifyReviewBlock）。
//
// ReadyForTag 与 verifyReviewItemsForHead 同一条口径：工作项正等着打 tag（run=waiting /
// verified、还没打 tag、有机器步骤）。评审需修改时 Build 那一步会显示受阻、Verify 显示
// 「待评审通过后放行」——但闸门真正拦的就是这一项，所以这里不能按 Verify 的 status 判。
// 返回的阻断原因原样来自 domain；第二项是判不了的原因。
func superAgentVerifyReviewBlock(item *store.Item, g domain.ItemGuidance) (string, string) {
	if item == nil {
		return "", "没有工作项投影，判不了评审是否阻断打 tag"
	}
	if !superAgentHasWorkflow(item) {
		return "", "这类项不跑代码链路，评审不阻断打 tag"
	}
	readyForTag := false
	if strings.TrimSpace(item.Tag) == "" {
		switch item.Run {
		case "waiting", "verified":
			readyForTag = true
		}
	}
	return domain.VerifyReviewBlock([]domain.VerifyReviewItem{{
		ID:            item.ID,
		ReviewVerdict: g.ReviewVerdict,
		ReviewStale:   g.ReviewStale,
		ReadyForTag:   readyForTag,
	}}), ""
}

// superAgentItemStage 算单个工作项的当前阶段。
//
// 复用页面同一份 buildItemGuidance：它的输入就是这里已经加载好的投影与状态，
// 因此对话里看到的阶段与工作项详情页 / 审计快照逐项一致，不存在第二套判据。
func (s *Server) superAgentItemStage(r *http.Request, ledger *itemStatusLedger, it *store.Item, st domain.ItemStatus) (stage, label, unknown string) {
	// 不跑代码链路的项先判掉：这一步不必去重放 Backlog 生成记录，也避免了把「没有五步」
	// 说成「判不了」。判据与 domain.ItemStageBlock 的 HasWorkflow 同一条。
	if !superAgentHasWorkflow(it) {
		return stageKeyUnknown, "", "这类项不跑代码链路，五步阶段不适用"
	}
	g := s.buildItemGuidance(r, ledger, it, st)
	key, lbl, reason := superAgentCurrentStage(superAgentStages(g.Pipeline), true)
	if reason != "" {
		return stageKeyUnknown, "", reason
	}
	return key, lbl, ""
}

// stageKeyUnknown 是「阶段判不了」的统一写法：页面与对话都用它，不拿默认阶段冒充。
const stageKeyUnknown = "unknown"

// superAgentReviewBlocker 是评审结构化结论里的一条阻断项，字段与 domain.AIReviewBlocker 对齐。
type superAgentReviewBlocker struct {
	ID       string `json:"id,omitempty"`
	File     string `json:"file,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Lines    string `json:"lines,omitempty"`
	Evidence string `json:"evidence,omitempty"`
	Fix      string `json:"fix,omitempty"`
	Verify   string `json:"verify,omitempty"`
}

// toolReviewItem 跑一次 AI 代码评审并给出「结论 + 阻断项清单」。
//
// 复用 POST /api/items/{id}/assist（action=ai_review）：权限、锁定、worker 归口、
// 模型调用与落账全走既有那一份实现，这里不新写评审。assist 的响应已带回最新 notes
// 与 guidance，所以评审记录与结论都从同一次读回里取，不另外猜。
func (s *Server) toolReviewItem(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		ItemID string `json:"itemId"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("review_item")
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	if args.UnitID == "" || args.ItemID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 itemId 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/items/"+url.PathEscape(args.ItemID)+"/assist?pbc="+url.QueryEscape(u.ID),
		map[string]any{"action": "ai_review"})
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK && code != http.StatusAccepted {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		return superAgentToolOutcome{}, fmt.Errorf("评审已提交但回执无法解析：%w", err)
	}
	reviewText, reviewModel := latestReviewNote(resp)
	payload := map[string]any{
		"ok": true, "unitId": u.ID, "projectId": u.Proj, "itemId": args.ItemID,
		"sessionId": req.SessionID,
	}
	summary := fmt.Sprintf("已为工作项 %s 跑了一次 AI 代码评审", args.ItemID)
	if reviewText == "" {
		// 入口成功但没有评审记录：不编结论，如实说判不了。
		payload["conclusion"] = "unknown"
		payload["conclusionSource"] = "missing-review-note"
		payload["note"] = "评审已返回，但没有找到这次评审的结论文本，判不了；请刷新工作项详情核对"
		summary += "，但没有拿到结论文本（判不了）"
	} else {
		parsed := domain.ParseAIReviewStructured(reviewText)
		payload["conclusion"] = parsed.Verdict
		payload["conclusionSummary"] = parsed.Summary
		payload["structured"] = parsed.HasStructured
		if reviewModel != "" {
			payload["model"] = reviewModel
		}
		if parsed.HasStructured {
			blockers := make([]superAgentReviewBlocker, 0, len(parsed.Blockers))
			for _, b := range parsed.Blockers {
				blockers = append(blockers, superAgentReviewBlocker{
					ID: b.ID, File: b.File, Symbol: b.Symbol, Lines: b.Lines,
					Evidence: b.Evidence, Fix: b.Fix, Verify: b.Verify,
				})
			}
			payload["blockers"] = blockers
			if len(parsed.NeedsVerification) > 0 {
				payload["needsVerification"] = parsed.NeedsVerification
			}
			if len(parsed.Suggestions) > 0 {
				payload["suggestions"] = parsed.Suggestions
			}
		} else {
			// 没有结构化 JSON 块时只回原始结论文本，不替模型编条目。
			payload["rawConclusion"] = truncateRunes(reviewText, 800)
		}
		summary = fmt.Sprintf("工作项 %s 的 AI 代码评审结论：%s", args.ItemID, reviewConclusionText(parsed.Verdict))
		if parsed.Summary != "" {
			summary += "（" + parsed.Summary + "）"
		}
		if len(parsed.Blockers) > 0 {
			summary += fmt.Sprintf("，%d 条阻断项", len(parsed.Blockers))
		}
	}
	// 与打 tag 闸同一口径：这一项如果正等着打 tag，评审结论会不会挡住它。
	// assist 回执里只有 notes / guidance，没有工作项投影，所以再走一次 GET /api/items/{id}
	// 取同一份详情（与 get_item_detail 同一个接口），不在这里另拼一份状态。
	detail, detailErr := s.superAgentItemDetail(ctx, role, u.ID, args.ItemID)
	if detailErr != nil {
		payload["verifyBlockUnknown"] = "评审后回读工作项详情失败，判不了打 tag 会不会被拦：" + detailErr.Error()
	} else if g, ok := superAgentGuidance(detail); ok {
		if item, ok := detail["item"].(map[string]any); ok {
			flat, _ := json.Marshal(item)
			var eff store.Item
			_ = json.Unmarshal(flat, &eff)
			if block, unknown := superAgentVerifyReviewBlock(&eff, g); block != "" {
				payload["verifyBlock"] = block
				summary += "；打 tag 会被拦住：" + block
			} else if unknown != "" {
				payload["verifyBlockUnknown"] = unknown
			}
		}
	}
	return superAgentToolOutcome{
		Payload:    payload,
		Summary:    summary,
		NotifyUnit: u.ID,
		NavTarget: &store.SessionNavTarget{
			View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID,
			Label: "查看评审结论 · " + args.ItemID,
		},
	}, nil
}

// superAgentItemDetail 读一次工作项详情（GET /api/items/{id}?pbc=…），与 get_item_detail 同一个接口。
func (s *Server) superAgentItemDetail(ctx context.Context, role Role, unitID, itemID string) (map[string]any, error) {
	code, body, err := s.invokeAsRole(ctx, role, http.MethodGet,
		"/api/items/"+url.PathEscape(itemID)+"?pbc="+url.QueryEscape(unitID), nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, extractAPIError(code, body)
	}
	var detail map[string]any
	if err := json.Unmarshal(body, &detail); err != nil {
		return nil, fmt.Errorf("读取工作项详情失败：%w", err)
	}
	return detail, nil
}

// latestReviewNote 从 assist 回执里取最后一条 AI 代码评审记录（正文与模型名）。
func latestReviewNote(resp map[string]any) (text, model string) {
	notes, ok := resp["notes"].([]any)
	if !ok {
		return "", ""
	}
	for i := len(notes) - 1; i >= 0; i-- {
		note, _ := notes[i].(map[string]any)
		if note == nil {
			continue
		}
		if stringField(note, "kind") == "ai" && stringField(note, "action") == "ai_review" {
			return strings.TrimSpace(stringField(note, "text")), stringField(note, "model")
		}
	}
	return "", ""
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// reviewConclusionText 把评审结论翻成一句中文；判不了就说判不了。
func reviewConclusionText(verdict string) string {
	switch verdict {
	case "pass":
		return "通过"
	case "changes_requested":
		return "需修改（打 tag 会被拦住）"
	case "needs_verification":
		return "判不了（需要补核查证据）"
	case "unknown":
		return "判不了"
	case "":
		return "判不了（评审文本里没有明确结论）"
	}
	return verdict
}
