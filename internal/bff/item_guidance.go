package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件实现工作项引导式预检、协作对话落账与工作项待办决策聚合（#IL1P9Q）。
//
// 所有判断与建议都严格来自账本中的真实文档、工作项与执行事实：
//   - GET /api/items/{id} 附带 guidance 与 notes，前端据此展示 6 阶段进度、候选预填与置顶决策卡；
//   - POST /api/items/{id}/assist 支持「确认准入并立即发起（admit_and_run）」与「协作对话补充（note）」，
//     所有消息与输入变更经 Store.Append 落链并推 SSE；
//   - GET /api/item-decisions 只读聚合各活跃单元的待处理工作项决策，供通知中心与侧栏红点实时展示。

const maxItemNoteBytes = 4 << 10

var (
	inlineDataRe   = regexp.MustCompile(`(?m)^\s*[-*•]?\s*数据范围\s*[:：]\s*(.+?)\s*$`)
	inlineAcceptBy = regexp.MustCompile(`(?m)^\s*[-*•]?\s*验收人\s*[:：]\s*(.+?)\s*$`)
	inlineComplyBy = regexp.MustCompile(`(?m)^\s*[-*•]?\s*合规(?:背责)?人\s*[:：]\s*(.+?)\s*$`)
)

func (s *Server) buildItemGuidance(r *http.Request, ledger *itemStatusLedger, it *store.Item, status domain.ItemStatus) domain.ItemGuidance {
	v := ledger.view
	var projID string
	if ledger.units != nil {
		for _, u := range ledger.units.Units {
			if u.ID == it.PBC {
				projID = u.Proj
				break
			}
		}
	}

	docs := make([]domain.ItemDocStatus, 0, 5)
	brdReady, brdVer := false, ""
	if projID != "" && len(ledger.registry) > 0 {
		if brd, err := store.ProjectBRD(ledger.registry, projID); err == nil && brd != nil && brd.V != "" {
			brdReady, brdVer = true, brd.V
		}
	}
	docs = append(docs, domain.ItemDocStatus{Key: "brd", Label: "BRD 需求说明", Ready: brdReady, Version: brdVer})

	for _, meta := range []struct {
		art   domain.Artifact
		key   string
		label string
	}{
		{domain.AD, "ad", "AD 架构设计"},
		{domain.PRD, "prd", "PRD 产品说明"},
		{domain.AT, "at", "AT 验收标准"},
		{domain.Backlog, "backlog", "Backlog 拆分"},
	} {
		vs := v.Versions[meta.art]
		if len(vs) > 0 {
			last := vs[len(vs)-1]
			docs = append(docs, domain.ItemDocStatus{
				Key: meta.key, Label: meta.label, Ready: true, Version: last.V, Source: last.Source,
			})
		} else {
			docs = append(docs, domain.ItemDocStatus{Key: meta.key, Label: meta.label})
		}
	}

	adm := domain.Admit(s.admitInput(v, it))
	if reason, err := s.backlogUnconfirmed(r, it.PBC, *it); err == nil && reason != nil {
		adm.Pass = false
		for _, text := range reason {
			adm.Reasons = append(adm.Reasons, domain.AdmitCheck{
				Key: "backlog:confirmed", Label: "Backlog 版本", Hard: true, Verdict: domain.AdmitFail,
				Detail: text, Missing: text, Ask: "项目创建者/PA", Fix: "在 Backlog 草稿里逐项处理核对清单，再点确认",
			})
		}
	}
	if conflicts, err := s.backlogBlockingConflicts(r, it.PBC, *it); err == nil && len(conflicts) > 0 {
		adm.Pass = false
		for _, conflict := range conflicts {
			adm.Reasons = append(adm.Reasons, domain.AdmitCheck{
				Key: "conflict:" + conflict.ID, Label: "待确认项", Hard: true, Verdict: domain.AdmitFail,
				Detail:  conflict.Reason,
				Missing: fmt.Sprintf("阻塞待确认项 %s（%s）还没有答复", conflict.ID, conflict.Rule),
				Ask:     "项目创建者/PA",
				Fix:     fmt.Sprintf("先在 Backlog 待确认项里答复 %s 再发起执行", conflict.ID),
			})
		}
	}

	// 同单元其他工作项已声明的数据范围，按编号排序以保持确定性。
	var siblingData []string
	for _, id := range slices.Sorted(maps.Keys(v.Items)) {
		other := v.Items[id]
		if other == nil || other.ID == it.ID || len(other.Data) == 0 {
			continue
		}
		siblingData = append(siblingData, other.Data...)
	}

	var adText, backlogText string
	if vs := v.Versions[domain.AD]; len(vs) > 0 {
		adText = vs[len(vs)-1].MD
	}
	if vs := v.Versions[domain.Backlog]; len(vs) > 0 {
		backlogText = vs[len(vs)-1].MD
	}

	testPass, testTotal, testScope, buildDigest, deployURL := itemExecutionEvidence(it.ID, ledger.facts)
	waitingForTag := it.Kind == "Story" && it.Tag == "" && (it.Run == "verified" || status.Node == "打 tag 进池")

	return domain.BuildItemGuidance(domain.ItemGuidanceInput{
		ID:              it.ID,
		Title:           it.Title,
		Kind:            it.Kind,
		Run:             it.Run,
		Tag:             it.Tag,
		Blocked:         it.Blocked,
		Failed:          it.Failed,
		HasWorkflow:     it.Kind == "Story" && len(it.Steps) > 0,
		WaitingForTag:   waitingForTag,
		Step:            it.Step,
		StepsTotal:      len(it.Steps),
		Accept:          it.Accept,
		Data:            it.Data,
		AcceptBy:        it.AcceptBy,
		ComplyBy:        it.ComplyBy,
		Admit:           adm,
		Spec:            it.SpecDelivery,
		Docs:            docs,
		ADText:          adText,
		BacklogText:     backlogText,
		SiblingData:     siblingData,
		TestPass:        testPass,
		TestTotal:       testTotal,
		TestScope:       testScope,
		BuildDigest:     buildDigest,
		DeployURL:       deployURL,
		CanConfirmAdmit: true,
	})
}

func itemExecutionEvidence(itemID string, facts []store.Fact) (pass, total int, scope, digest, deployURL string) {
	// 只取最近一轮规格重开/补丁之后的事实，保持与前端 roundFacts 口径一致。
	start := 0
	for i, f := range facts {
		if f.Type == store.FactSpecDelivery && factItemID(f.Payload) == itemID {
			var p struct {
				Action string `json:"action"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && (p.Action == "reopen" || p.Action == "patch") {
				start = i + 1
			}
		}
	}
	for _, f := range facts[start:] {
		if factItemID(f.Payload) != itemID {
			continue
		}
		switch f.Type {
		case store.FactTestRun:
			var p struct {
				Pass  int    `json:"pass"`
				Total int    `json:"total"`
				Scope string `json:"scope"`
			}
			if json.Unmarshal(f.Payload, &p) == nil {
				pass, total, scope = p.Pass, p.Total, p.Scope
			}
		case store.FactBuildSucceeded:
			var p struct {
				Digest string `json:"digest"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.Digest != "" {
				digest = p.Digest
			}
		case store.FactDeploySucceeded:
			var p struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.URL != "" {
				deployURL = p.URL
			}
		}
	}
	return pass, total, scope, digest, deployURL
}

// applyItemInputs 是 POST /api/items/{id}/inputs 与 assist(admit_and_run/note) 共用的落账实现。
func (s *Server) applyItemInputs(r *http.Request, c reqCtx, accept, data []string, acceptBy, complyBy string) (bool, error) {
	accept, data = cleanInputs(accept), cleanInputs(data)
	acceptBy = strings.TrimSpace(acceptBy)
	complyBy = strings.TrimSpace(complyBy)
	if len(accept) == 0 && len(data) == 0 && acceptBy == "" && complyBy == "" {
		return false, nil
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return false, err
	}
	it := v.Items[c.ItemID]
	if it == nil {
		return false, fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	payload := map[string]any{
		"id": c.ItemID, "accept": accept, "data": data,
		"acceptBy": acceptBy, "complyBy": complyBy, "by": c.Role.String(),
	}
	condition := store.AppendCondition{AfterSeq: v.Seq}
	if state := it.SpecDelivery; state != nil {
		if err := explicitSpecScope(r); err != nil {
			return false, err
		}
		if err := c.requireSigned(); err != nil {
			return false, err
		}
		if it.Tag != "" || it.Run == "failed" || it.Run == "tagged" || it.Run == "published" || specCommitTagged(v, state.Commit) {
			return false, fmt.Errorf("%w：本轮输入已锁定", errSpecConflict)
		}
		switch state.Stage {
		case domain.SpecDraft, domain.SpecClarification, domain.SpecReview, domain.SpecReturned:
		default:
			return false, fmt.Errorf("%w：%s 阶段的输入已锁定", errSpecConflict, state.Stage)
		}
		acceptChanged := len(accept) != 0 && !slices.Equal(accept, it.Accept)
		dataChanged := len(data) != 0 && !slices.Equal(data, it.Data)
		switch {
		case acceptChanged || dataChanged:
			item := *it
			if acceptChanged {
				item.Accept = accept
			}
			next := *state
			next.Revision++
			next, err := prepareSpecCandidate(next, &item)
			if err != nil {
				return false, err
			}
			if state.Stage == domain.SpecReturned {
				next.Stage, next.Reason = state.Stage, state.Reason
			}
			condition.Before = []store.PendingFact{{Type: store.FactItemInputs, Payload: payload}}
			if _, err := s.Log.Append(r.Context(), c.PBC, store.FactSpecDelivery, c.Role.String(),
				store.SpecDeliveryFact{ID: it.ID, Action: "inputs", State: next}, condition); err != nil {
				return false, err
			}
			s.wakeSpecWorkflow(r.Context(), next)
		case (acceptBy != "" && acceptBy != it.AcceptBy) || (complyBy != "" && complyBy != it.ComplyBy):
			if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemInputs, c.Role.String(), payload, condition); err != nil {
				return false, err
			}
		default:
			return false, nil
		}
	} else {
		if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemInputs, c.Role.String(), payload, condition); err != nil {
			return false, err
		}
	}
	s.publish(c.PBC, "item.admit.inputs", map[string]any{"id": c.ItemID})
	return true, nil
}

func (s *Server) appendItemNote(ctx context.Context, pbc, actor string, note store.ItemNote) error {
	if strings.TrimSpace(note.Text) == "" {
		return nil
	}
	if _, err := s.Log.Append(ctx, pbc, store.FactItemNote, actor, note); err != nil {
		return err
	}
	s.publish(pbc, "item.note", map[string]any{"id": note.ID, "kind": note.Kind})
	return nil
}

func parseInlineAssistInputs(text string) (data []string, acceptBy, complyBy string) {
	if m := inlineDataRe.FindStringSubmatch(text); len(m) == 2 {
		raw := strings.FieldsFunc(m[1], func(r rune) bool {
			return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
		})
		data = cleanInputs(raw)
	}
	if m := inlineAcceptBy.FindStringSubmatch(text); len(m) == 2 {
		acceptBy = strings.TrimSpace(m[1])
	}
	if m := inlineComplyBy.FindStringSubmatch(text); len(m) == 2 {
		complyBy = strings.TrimSpace(m[1])
	}
	return data, acceptBy, complyBy
}

// assistItem 是 POST /api/items/{id}/assist：工作项协作对话与「确认准入并立即发起」统一入口。
func (s *Server) assistItem(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	var in struct {
		Action   string   `json:"action"` // note | admit_and_run
		Mode     string   `json:"mode"`   // steer | queue
		Text     string   `json:"text"`
		Accept   []string `json:"accept"`
		Data     []string `json:"data"`
		AcceptBy string   `json:"acceptBy"`
		ComplyBy string   `json:"complyBy"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	action := strings.TrimSpace(in.Action)
	if action == "" {
		action = "note"
	}
	mode := strings.TrimSpace(in.Mode)
	if mode != "queue" {
		mode = "steer"
	}
	text := strings.TrimSpace(in.Text)
	if len(text) > maxItemNoteBytes {
		return fmt.Errorf("%w：协作消息不能超过 4 KiB", errBadRequest)
	}

	switch action {
	case "admit_and_run":
		if err := c.require(ActBuild); err != nil {
			return err
		}
		hasInputs := len(cleanInputs(in.Accept)) > 0 || len(cleanInputs(in.Data)) > 0 ||
			strings.TrimSpace(in.AcceptBy) != "" || strings.TrimSpace(in.ComplyBy) != ""
		if hasInputs {
			if err := c.require(ActBacklog); err != nil {
				return err
			}
			if _, err := s.applyItemInputs(r, c, in.Accept, in.Data, in.AcceptBy, in.ComplyBy); err != nil {
				return err
			}
		}
		userMsg := text
		if userMsg == "" {
			userMsg = "确认准入信息并发起执行"
		}
		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID: c.ItemID, Kind: "user", Mode: mode, Action: "admit_and_run", Text: userMsg, By: c.Role.String(),
		}); err != nil {
			return err
		}
		// 复用 runItem 的同一套准入校验、工作流冲突保护与启动落账，确保零状态漂移。
		if err := s.runItemWithHook(w, r, c, func(inst string) {
			_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
				ID: c.ItemID, Kind: "system", Action: "run_started",
				Text: fmt.Sprintf("已确认准入并启动执行（实例 %s），正在按链路推进。", inst),
				By:   "system",
			})
		}); err != nil {
			return err
		}
		return nil

	case "note":
		if err := c.require(ActBacklog); err != nil {
			return err
		}
		if text == "" {
			return fmt.Errorf("%w：请输入要补充或沟通的内容", errBadRequest)
		}
		v, err := s.load(r, c.PBC)
		if err != nil {
			return err
		}
		if v.Items[c.ItemID] == nil {
			return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
		}
		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID: c.ItemID, Kind: "user", Mode: mode, Action: "note", Text: text, By: c.Role.String(),
		}); err != nil {
			return err
		}

		// 若用户在消息里明确写出了「数据范围：/验收人：/合规背责人：」，同步写入准入输入。
		parsedData, parsedAcceptBy, parsedComplyBy := parseInlineAssistInputs(text)
		inputsUpdated := false
		if len(parsedData) > 0 || parsedAcceptBy != "" || parsedComplyBy != "" {
			if updated, err := s.applyItemInputs(r, c, nil, parsedData, parsedAcceptBy, parsedComplyBy); err == nil {
				inputsUpdated = updated
			}
		}

		ledger, err := s.loadItemStatusLedger(r, c.PBC)
		if err != nil {
			return err
		}
		it := ledger.view.Items[c.ItemID]
		status := itemStatus(ledger, it, c)
		guidance := s.buildItemGuidance(r, ledger, it, status)

		reply := buildAssistReply(it, guidance, inputsUpdated)
		if err := s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
			ID: c.ItemID, Kind: "system", Action: "reply", Text: reply, By: "system",
		}); err != nil {
			return err
		}
		// 重新加载最新 notes 返回给前端。
		v2, err := s.load(r, c.PBC)
		if err != nil {
			return err
		}
		var notes []store.ItemNote
		if updatedItem := v2.Items[c.ItemID]; updatedItem != nil {
			notes = updatedItem.Notes
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":            c.ItemID,
			"inputsUpdated": inputsUpdated,
			"notes":         notes,
			"guidance":      guidance,
		})
		return nil

	default:
		return fmt.Errorf("%w：未知协作动作 %q", errBadRequest, action)
	}
}

func buildAssistReply(it *store.Item, guidance domain.ItemGuidance, inputsUpdated bool) string {
	var parts []string
	if inputsUpdated {
		parts = append(parts, "已从你的消息提取并保存了准入字段到账本。")
	} else {
		parts = append(parts, fmt.Sprintf("已将你的补充说明记录到 %s 的账本上下文。", it.ID))
	}
	if d := guidance.PendingDecision; d != nil {
		switch d.Kind {
		case "admit":
			parts = append(parts, fmt.Sprintf("当前仍处于「准入预检」：%s。你可以在左侧卡片确认预填值后点击「确认并立即发起执行」，或在这里按「数据范围：表名 / 验收人：姓名 / 合规背责人：姓名」补充。", d.Title))
		case "clarification":
			parts = append(parts, fmt.Sprintf("当前暂停在「Clarify 澄清」（%d 项待澄清），请到左侧业务规格区补齐并保存后自动续跑。", len(d.Questions)))
		case "plan_review":
			parts = append(parts, "当前暂停在「Plan & Tasks 方案确认」，审阅完 spec.md/plan.md 后点击确认即可自动开始编码与测试。")
		case "plan_revise":
			parts = append(parts, "方案已退回，请在左侧选择存储或调整业务规格后重出方案。")
		case "tag":
			parts = append(parts, "机器步骤已跑完，可前往「验证」页确认验收并打 tag 进入项目发布池。")
		case "intervene":
			parts = append(parts, "上一轮执行受阻或失败，排查原因后可点击「重新发起执行」。")
		}
	} else if it.Run == "running" {
		parts = append(parts, "当前工作项正在执行中，补充说明已留痕，可继续观察实时步骤与测试结果。")
	} else if it.Tag != "" || it.Run == "tagged" || it.Run == "published" {
		parts = append(parts, fmt.Sprintf("该工作项已打 tag（%s），后续变更请新建工作项。", it.Tag))
	} else {
		parts = append(parts, "当前准入条件已满足，可以直接点击「发起执行」启动交付流水线。")
	}
	return strings.Join(parts, "")
}

type itemDecisionTodo struct {
	ProjectID     string                      `json:"projectId"`
	ProjectName   string                      `json:"projectName"`
	PBC           string                      `json:"pbc"`
	UnitName      string                      `json:"unitName"`
	ItemID        string                      `json:"itemId"`
	ItemTitle     string                      `json:"itemTitle"`
	Decision      domain.ItemPendingDecision  `json:"decision"`
	Suggestions   domain.ItemAdmitSuggestions `json:"suggestions"`
	CurrentInputs domain.ItemCurrentInputs    `json:"currentInputs"`
	CanQuickRun   bool                        `json:"canQuickRun"`
	UpdatedAt     string                      `json:"updatedAt,omitempty"`
}

// listItemDecisions 是 GET /api/item-decisions：只读聚合各活跃单元需要人处理的工作项决策。
// 它直接投影自各单元账本，不依赖外部会话网关试点，因此在默认工作台与本地 Docker 部署中即开即用。
func (s *Server) listItemDecisions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	ctx := r.Context()
	registry, _, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return err
	}
	projects, err := store.ProjectProjects(registry)
	if err != nil {
		return err
	}
	projByID := make(map[string]store.ProjectRow, len(projects.Projects))
	for _, p := range projects.Projects {
		projByID[p.ID] = p
	}

	todos := make([]itemDecisionTodo, 0)
	for _, u := range units.Units {
		if _, removed := units.Removed[u.ID]; u.ID == "" || removed {
			continue
		}
		proj := projByID[u.Proj]
		if proj.Archived {
			continue
		}
		ledger, err := s.loadItemStatusLedger(r, u.ID)
		if err != nil || ledger == nil || ledger.view == nil {
			continue
		}
		for _, id := range slices.Sorted(maps.Keys(ledger.view.Items)) {
			it := ledger.view.Items[id]
			if it == nil || it.Kind != "Story" {
				continue
			}
			status := itemStatus(ledger, it, c)
			guidance := s.buildItemGuidance(r, ledger, it, status)
			if guidance.PendingDecision == nil {
				continue
			}
			d := *guidance.PendingDecision
			// 判断能否在通知中心按建议值一键确认并发起：仅当只缺 data/owner 且目标口径已过，且有候选数据范围时允许。
			canQuickRun := false
			if d.Kind == "admit" {
				missingTarget := false
				for _, k := range guidance.Suggestions.MissingKeys {
					if k == "target" || strings.HasPrefix(k, "backlog:") || strings.HasPrefix(k, "conflict:") {
						missingTarget = true
						break
					}
				}
				hasData := len(guidance.CurrentInputs.Data) > 0 || len(guidance.Suggestions.Data) > 0
				if !missingTarget && hasData {
					canQuickRun = true
				}
			}
			projName := proj.Name
			if projName == "" {
				projName = u.Proj
			}
			todos = append(todos, itemDecisionTodo{
				ProjectID:     u.Proj,
				ProjectName:   projName,
				PBC:           u.ID,
				UnitName:      u.Name,
				ItemID:        it.ID,
				ItemTitle:     it.Title,
				Decision:      d,
				Suggestions:   guidance.Suggestions,
				CurrentInputs: guidance.CurrentInputs,
				CanQuickRun:   canQuickRun,
				UpdatedAt:     status.UpdatedAt,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"at":    time.Now().UTC().Format(time.RFC3339),
		"items": todos,
	})
	return nil
}
