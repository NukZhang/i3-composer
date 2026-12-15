package bff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 工作项统一五步（Gitee #IL2RJC）的接口层。
//
// 五步的名字、顺序与说明只有 domain.ItemStages 一处定义，这里只做两件事：
//   1. 把定义原样吐给前端（GET /api/item-stages），页面不再自己拼第二份；
//   2. 提供「单步重跑」入口（POST /api/items/{id}/stages/{stage}/run），
//      前置判据复用 domain.ItemStageBlock——与引导、准入同一批结论，不新造门槛。

// listItemStages 返回五步定义。只读、与账本无关，前端启动时取一次即可。
func (s *Server) listItemStages(w http.ResponseWriter, r *http.Request, _ reqCtx) error {
	if err := r.Context().Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"stages": domain.ItemStages()})
	return nil
}

// itemStagePrereqInput 把投影与事实折成「这一步能不能重跑」的判据。
//
// 全部来自已经落账的结论：spec / plan 的产出、澄清是否有人回答、测试与构建证据、
// 验收清单与 HEAD、AI 评审结论。缺证据就留空，由 domain 如实说判不了。
func (s *Server) itemStagePrereqInput(ledger *itemStatusLedger, it *store.Item, status domain.ItemStatus, stage string) domain.ItemStagePrereqInput {
	specState := aiSpecStateFromNotes(it.Notes)
	reviewVerdict, _, reviewStale, _, _ := reviewLoopStateFromFacts(it.ID, ledger.facts, it.Notes)
	testPass, testTotal, _, digest, _ := itemExecutionEvidence(it.ID, ledger.facts)

	hasSpec := specState.specReady ||
		(it.SpecDelivery != nil && strings.TrimSpace(it.SpecDelivery.Docs.Spec) != "")
	hasPlan := specState.planReady ||
		(it.SpecDelivery != nil && strings.TrimSpace(it.SpecDelivery.Docs.Plan) != "")
	clarifyAnswered := specState.clarifyAnswered || specState.clarifyAutoResolved || specState.clarifyChecked

	head := ""
	if len(ledger.view.Commits) > 0 {
		head = ledger.view.Commits[0].No
	}
	checksPass := 0
	for _, ck := range ledger.view.Checks {
		if ck.ST == domain.CheckPass {
			checksPass++
		}
	}
	checkCommit := ledger.view.CheckCommit
	if checkCommit == "" && len(ledger.view.Checks) > 0 {
		checkCommit = ledger.view.Checks[0].Commit
	}

	specLocked, _, reviewLocked := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly)
	if it.Tag != "" {
		specLocked, reviewLocked = true, true
	}
	return domain.ItemStagePrereqInput{
		Stage:               stage,
		HasWorkflow:         it.Kind == "Story" && len(it.Steps) > 0,
		SpecLocked:          specLocked,
		ReviewLocked:        reviewLocked,
		HasSpec:             hasSpec,
		HasClarifyQuestions: len(specState.clarifyQs) > 0,
		ClarifyAnswered:     clarifyAnswered,
		HasPlan:             hasPlan,
		PlanStale:           specState.planStale(),
		TestTotal:           testTotal,
		TestPass:            testPass,
		BuildDigest:         digest,
		ChecksTotal:         len(ledger.view.Checks),
		ChecksPass:          checksPass,
		CheckCommit:         checkCommit,
		HeadCommit:          head,
		ReviewVerdict:       reviewVerdict,
		ReviewStale:         reviewStale,
		Tag:                 it.Tag,
	}
}

// rerunItemStage 是 POST /api/items/{id}/stages/{stage}/run：单独重跑某一步。
//
// 语义刻意窄，每步只做一件已有的事，不发明新动作：
//   - Prepare：重新生成 spec.md（走 ai_specify 同一条模型调用与落账路径）；
//   - Clarify：重跑口径核查，把「还有几题没答 / 已无新增」如实落一条记录；
//   - Plan：重新生成 plan.md / tasks.md（走 ai_plan）；
//   - Build：重跑 AI 代码评审（实现与测试由交付工作流跑，重跑评审走 ai_review）；
//   - Verify：对当前 HEAD 的 AT 清单重做一次 AI 协助核验（与验证页同一接口）。
//
// 前置不齐时返回 400，reason 逐条点名缺什么——与引导里按钮的禁用理由同一句话。
func (s *Server) rerunItemStage(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	rawStage := r.PathValue("stage")
	stage, ok := domain.NormalizeItemStageKey(rawStage)
	if !ok {
		return fmt.Errorf("%w：认不出的阶段 %q（只支持 prepare / clarify / plan / build / verify）", errBadRequest, rawStage)
	}
	ledger, err := s.loadItemStatusLedger(r, c.PBC)
	if err != nil {
		return err
	}
	it := ledger.view.Items[c.ItemID]
	if it == nil {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	status := itemStatus(ledger, it, c)
	in := s.itemStagePrereqInput(ledger, it, status, stage)
	if _, missing := domain.ItemStageBlock(in); len(missing) > 0 {
		return fmt.Errorf("%w：%s 这一步现在不能重跑——%s", errBadRequest, domain.ItemStageName(stage), strings.Join(missing, "；"))
	}

	switch stage {
	case domain.ItemStagePrepare:
		return s.assistItemAction(w, r, c, map[string]any{"action": "ai_specify"})
	case domain.ItemStageClarify:
		return s.rerunClarifyStage(w, r, c, it, in)
	case domain.ItemStagePlan:
		return s.assistItemAction(w, r, c, map[string]any{"action": "ai_plan"})
	case domain.ItemStageBuild:
		return s.assistItemAction(w, r, c, map[string]any{"action": "ai_review"})
	case domain.ItemStageVerify:
		if err := c.require(ActAcceptAT); err != nil {
			return err
		}
		return s.checkAIReview(w, r, c)
	}
	return fmt.Errorf("%w：认不出的阶段 %q", errBadRequest, stage)
}

// rerunClarifyStage 重跑 Clarify：把当前 spec.md 的待澄清问题重新摊出来。
//
// 不发明新的问题，也不替用户回答：
//   - spec.md 里的问题还有未落账回答 → 400，点名还差几题；
//   - 全部已有回答（或本来就没有问题）→ 落一条 clarify_check，如实写「重跑后无新增待澄清项」。
//
// 这样「单独重跑」是可用的，同时没有把「没人回答」伪装成「已澄清」。
func (s *Server) rerunClarifyStage(w http.ResponseWriter, r *http.Request, c reqCtx, it *store.Item, in domain.ItemStagePrereqInput) error {
	specState := aiSpecStateFromNotes(it.Notes)
	if len(specState.clarifyQs) > 0 && !in.ClarifyAnswered {
		return fmt.Errorf("%w：Clarify 重跑发现 %d 个待澄清问题还没有落账回答，请先在澄清面板回答后再重跑", errBadRequest, len(specState.clarifyQs))
	}
	text := fmt.Sprintf("重跑 Clarify 口径核查：当前 spec.md 的 %d 个待澄清问题均有落账回答，无新增待澄清项。", len(specState.clarifyQs))
	if len(specState.clarifyQs) == 0 {
		text = "重跑 Clarify 口径核查：当前 spec.md 未提出待澄清问题，无新增待澄清项。"
	}
	if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
		ID: c.ItemID, Kind: "system", Action: "clarify_check", Stage: domain.ItemStageClarify, Text: text, By: c.Role.String(),
	}); err != nil {
		return err
	}
	s.triggerDefaultGitLabSpecSync(c.PBC, c.ItemID, c.Role.String(), "clarify_check")
	return s.writeAssistSnapshot(w, r, c, map[string]any{"stage": domain.ItemStageClarify, "rerun": true})
}

// assistItemAction 把重跑请求折回 assist 的同一条入口：
// 复用那里的权限、锁定、worker 归口、模型调用与落账，不复制一份实现。
//
// 请求体是这里自己造的最小 JSON；assistItem 只读 action / text 这几个字段，其余为零值。
func (s *Server) assistItemAction(w http.ResponseWriter, r *http.Request, c reqCtx, body map[string]any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	clone := r.Clone(r.Context())
	clone.Body = io.NopCloser(bytes.NewReader(raw))
	return s.assistItem(w, clone, c)
}
