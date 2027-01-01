package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件实现工作项引导式预检、真实大模型（s.WorkerModel）驱动的 Spec Kit 交互、
// 协作对话落账与工作项待办决策聚合（#IL1P9Q / #IL1PGB）。
//
// 所有判断、建议与 AI 产出均严格留痕在账本事实中：
//   - GET /api/items/{id} 附带 guidance（含 docs、pipeline、pendingDecision、suggestions、stackNotice、modelConfigured）与 notes；
//   - POST /api/items/{id}/assist 支持：
//     * admit_and_run：单步补齐准入输入并复用 runItem 启动真实 Dapr Workflow；
//     * ai_specify：调用 s.WorkerModel 基于 BRD/AD/Backlog 生成 spec.md 与业务澄清问题；
//     * clarify_answer：记录用户澄清回答，可选立即自动调用 ai_plan 生成方案与任务；
//     * ai_plan：调用 s.WorkerModel 结合澄清回答与 AD 架构声明生成 plan.md / tasks.md；
//     * note：记录插话/排队协作消息，自动提取行内准入字段，配置模型时调用真实 AI 回复。
//   - GET /api/item-decisions 只读聚合各活跃单元需要人处理的工作项决策。

const maxItemNoteBytes = 8 << 10

var (
	inlineDataRe    = regexp.MustCompile(`(?m)^\s*[-*•]?\s*数据范围\s*[:：]\s*(.+?)\s*$`)
	inlineAcceptBy  = regexp.MustCompile(`(?m)^\s*[-*•]?\s*验收人\s*[:：]\s*(.+?)\s*$`)
	inlineComplyBy  = regexp.MustCompile(`(?m)^\s*[-*•]?\s*合规(?:背责)?人\s*[:：]\s*(.+?)\s*$`)
	clarifyItemRe   = regexp.MustCompile(`^\s*(?:[-*•]|\d+[\.、\)）])\s*(.+?)\s*$`)
	protoTitleRe    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	protoTokenRe    = regexp.MustCompile(`(--(?:color-primary|bg|surface|ink)[^:;]*:[^;}\n]+)`)
	protoRouteRe    = regexp.MustCompile(`(?:data-route|route)\s*[:=]\s*['"](/[^'"]+)['"]`)
	protoActRe      = regexp.MustCompile(`data-act=["']([a-zA-Z0-9_-]+)["']`)
	protoLedgerCode = regexp.MustCompile(`\b(FG-0[1-7]|Z0[1-3])\b`)
)

// latestUploadedHTMLProto 查找单元最新已上传的 HTML 交互原型元信息及对应版本号。
func latestUploadedHTMLProto(v *store.View) (*store.PrototypeImport, string) {
	if v == nil {
		return nil, ""
	}
	if ps := v.Versions[domain.Proto]; len(ps) > 0 {
		last := ps[len(ps)-1]
		if last.PrototypeImportSeq > 0 {
			for i := range v.ProtoImports {
				imp := &v.ProtoImports[i]
				if imp.Seq == last.PrototypeImportSeq && imp.MediaType == "text/html" && imp.Digest != "" {
					return imp, last.V
				}
			}
		}
	}
	for i := len(v.ProtoImports) - 1; i >= 0; i-- {
		imp := &v.ProtoImports[i]
		if imp.MediaType == "text/html" && imp.Digest != "" {
			return imp, imp.DeliveryVersion
		}
	}
	return nil, ""
}

// summarizePrototypeHTML 从已上传 HTML 交互原型中提炼紧凑的结构清单（标题、主色 token、路由、交互动作、表单编号），
// 既让大模型准确掌握原型全貌以 100% 还原，又避免把百 KB 原始 HTML 直接塞进上下文。
func summarizePrototypeHTML(raw []byte) string {
	text := string(raw)
	var parts []string
	if m := protoTitleRe.FindStringSubmatch(text); len(m) == 2 {
		if title := strings.TrimSpace(m[1]); title != "" {
			parts = append(parts, "页面标题："+title)
		}
	}
	collectUnique := func(matches [][]string, limit int) []string {
		var out []string
		seen := map[string]bool{}
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			val := strings.TrimSpace(m[1])
			if val == "" || seen[val] {
				continue
			}
			seen[val] = true
			out = append(out, val)
			if len(out) >= limit {
				break
			}
		}
		return out
	}
	if tokens := collectUnique(protoTokenRe.FindAllStringSubmatch(text, -1), 6); len(tokens) > 0 {
		parts = append(parts, "核心设计 Token："+strings.Join(tokens, "；"))
	}
	if codes := collectUnique(protoLedgerCode.FindAllStringSubmatch(text, -1), 12); len(codes) > 0 {
		parts = append(parts, "业务表单/报表编号："+strings.Join(codes, "、"))
	}
	if routes := collectUnique(protoRouteRe.FindAllStringSubmatch(text, -1), 16); len(routes) > 0 {
		parts = append(parts, "主要页面路由："+strings.Join(routes, "、"))
	}
	if acts := collectUnique(protoActRe.FindAllStringSubmatch(text, -1), 24); len(acts) > 0 {
		parts = append(parts, "关键交互钩子（data-act）："+strings.Join(acts, "、"))
	}
	return strings.Join(parts, "\n")
}

func isItemWaitingForTag(it *store.Item, status domain.ItemStatus) bool {
	if it == nil || it.Kind != "Story" || it.Tag != "" || status.ReadOnly {
		return false
	}
	if it.Run == "verified" {
		return true
	}
	if it.Run != "waiting" || len(it.Steps) == 0 || it.Step != len(it.Steps)-1 {
		return false
	}
	gate := it.Steps[it.Step]
	if gate.K != "tag" || !gate.Human || gate.St != "todo" {
		return false
	}
	for i := 0; i < it.Step; i++ {
		if it.Steps[i].K == "review" {
			// 第 5/7 步「AI 代码评审」在待打 tag 阶段可为 done / blocked / skipped / doing（手动复审中），
			// 不影响「自动化链路已完成、已到达人工闸门」的判定；评审结论为 changes_requested 时由门禁拦截放行。
			if it.Steps[i].St == "todo" {
				return false
			}
			continue
		}
		if it.Steps[i].St != "done" {
			return false
		}
	}
	return true
}

type aiSpecNotesState struct {
	specReady           bool
	specModel           string
	clarifyQs           []string
	clarifyAnswered     bool
	clarifyChecked      bool
	clarifyAutoResolved bool
	planReady           bool
	planModel           string
	// clarifyModel 是最后一条澄清决策记录上的模型：澄清若是人答的，那里没有模型，如实留空。
	clarifyModel string
	// 澄清决策与方案的落账序号：方案是否「过期」按二者先后判（Gitee #IL2RJC）。
	// 只记最新一条，比较的是「最新的澄清有没有晚于最新的方案」。
	clarifySeq int
	clarifyAt  string
	planSeq    int
	planAt     string
}

// planStale 判旧 Plan 是否已被更晚的澄清回答取代。
//
// 只认明确的人工/自动澄清（clarify_answer / clarify_auto_resolved / clarify_check），
// 并且只在两者都有落账序号时才判：历史记录缺序号就说判不了（false），不硬编一个先后。
func (st aiSpecNotesState) planStale() bool {
	if !st.planReady || st.clarifySeq == 0 || st.planSeq == 0 {
		return false
	}
	return st.clarifySeq > st.planSeq
}

func (st aiSpecNotesState) hasClarifyRecord() bool {
	return st.clarifyAnswered || st.clarifyChecked || st.clarifyAutoResolved || len(st.clarifyQs) > 0
}

func aiSpecStateFromNotes(notes []store.ItemNote) aiSpecNotesState {
	var st aiSpecNotesState
	for _, n := range notes {
		switch {
		case (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_specify" && strings.TrimSpace(n.Text) != "":
			st.specReady = true
			st.specModel = strings.TrimSpace(n.Model)
			st.clarifyModel = ""
			st.clarifyQs = slices.Clone(n.Questions)
			st.clarifyAnswered = false
			st.clarifyChecked = false
			st.clarifyAutoResolved = false
			st.planReady = false
			st.planModel = ""
			st.clarifySeq, st.clarifyAt = 0, ""
		case n.Kind == "user" && n.Action == "clarify_answer" && st.specReady:
			st.clarifyAnswered = true
			st.clarifySeq, st.clarifyAt = noteSeq(n), n.At
			st.clarifyModel = strings.TrimSpace(n.Model)
		case n.Action == "clarify_check" && st.specReady:
			st.clarifyChecked = true
			st.clarifySeq, st.clarifyAt = noteSeq(n), n.At
			if m := strings.TrimSpace(n.Model); m != "" {
				st.clarifyModel = m
			}
		case n.Action == "clarify_auto_resolved" && st.specReady:
			st.clarifyAutoResolved = true
			st.clarifySeq, st.clarifyAt = noteSeq(n), n.At
			if m := strings.TrimSpace(n.Model); m != "" {
				st.clarifyModel = m
			}
		case (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_plan" && strings.TrimSpace(n.Text) != "" && st.specReady:
			st.planReady = true
			st.planModel = strings.TrimSpace(n.Model)
			st.planSeq, st.planAt = noteSeq(n), n.At
		}
	}
	return st
}

// reviewModelFromNotes 取最后一条 AI 代码评审记录上记的模型；没记返回空串（判不了）。
func reviewModelFromNotes(notes []store.ItemNote) string {
	for i := len(notes) - 1; i >= 0; i-- {
		if notes[i].Kind == "ai" && notes[i].Action == "ai_review" && strings.TrimSpace(notes[i].Model) != "" {
			return strings.TrimSpace(notes[i].Model)
		}
	}
	return ""
}

// noteSeq 取记录落账序号；测试夹具可能没带 seq，返回 0 表示「判不了先后」。
func noteSeq(n store.ItemNote) int {
	if n.Seq > 0 {
		return n.Seq
	}
	return 0
}

func reviewLoopStateFromFacts(itemID string, facts []store.Fact, notes []store.ItemNote) (verdict, summary string, stale bool, reworkCount int, reworkReason string) {
	var latestRunSeq, latestReviewSeq, latestReworkSeq int
	var latestReviewText, latestReworkText string
	for _, f := range facts {
		if factItemID(f.Payload) != itemID {
			continue
		}
		switch f.Type {
		case store.FactItemRunStarted:
			latestRunSeq = f.Seq
		case store.FactItemNote:
			var n store.ItemNote
			if json.Unmarshal(f.Payload, &n) != nil {
				continue
			}
			switch {
			case n.Kind == "ai" && n.Action == "ai_review":
				latestReviewSeq = f.Seq
				latestReviewText = n.Text
			case n.Action == "review_rework":
				reworkCount++
				latestReworkSeq = f.Seq
				latestReworkText = n.Text
			}
		}
	}
	// 兜底：若测试夹具未通过 FactItemNote 注入，则从投影后的 it.Notes 读取。
	if latestReviewSeq == 0 && reworkCount == 0 {
		for _, n := range notes {
			switch {
			case n.Kind == "ai" && n.Action == "ai_review":
				latestReviewText = n.Text
			case n.Action == "review_rework":
				reworkCount++
				latestReworkText = n.Text
			}
		}
	}
	if strings.TrimSpace(latestReviewText) != "" {
		if latestRunSeq > 0 && latestReviewSeq > 0 && latestRunSeq > latestReviewSeq {
			// 新一轮交付执行发生在旧评审之后，旧评审结论已过期，需重新 AI 复审。
			stale = true
		} else {
			verdict, summary = domain.ParseAIReviewVerdict(latestReviewText)
		}
	}
	if reworkCount > 0 && latestReworkSeq >= latestRunSeq {
		reworkReason = truncateRunes(latestReworkText, 180)
	}
	return verdict, summary, stale, reworkCount, reworkReason
}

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
	// 跨账本生成必须有登记凭据。无凭据时两个检查都没有候选版本。
	if !ledger.noGenerationProof {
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

	}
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
		adText = domain.EffectiveADMarkdown(vs[len(vs)-1], domain.ADMarkdownMeta{UnitID: v.PBC, UnitName: v.Name})
	}
	if vs := v.Versions[domain.Backlog]; len(vs) > 0 {
		backlogText = vs[len(vs)-1].MD
	}

	testPass, testTotal, testScope, buildDigest, deployURL := itemExecutionEvidence(it.ID, ledger.facts)
	waitingForTag := isItemWaitingForTag(it, status)
	specState := aiSpecStateFromNotes(it.Notes)
	reviewVerdict, reviewSummary, reviewStale, reworkCount, reworkReason := reviewLoopStateFromFacts(it.ID, ledger.facts, it.Notes)
	pbcKey := it.PBC
	if pbcKey == "" && v != nil {
		pbcKey = v.PBC
	}
	reworkRunning, reworkStage := s.getReworkState(pbcKey, it.ID)
	reviewRunning, reviewStage := s.getReviewState(pbcKey, it.ID)
	stageEvidence := s.buildHistoricalStageEvidence(r, ledger, it, specState.specReady, specState.hasClarifyRecord(), specState.planReady)
	modelConfigured := s.WorkerModel != nil
	modelName := ""
	if s.WorkerModel != nil {
		modelName = s.WorkerModel.Name()
	}
	// 五步口径要的「谁做的、什么模型、输入哪一版」（Gitee #IL2RJC）：
	// 全部取自账本已有记录，没记就留空由页面标「判不了」，不拿配置默认值冒充实际调用。
	inputVer := prepareInputVersion(ledger)

	return domain.BuildItemGuidance(domain.ItemGuidanceInput{
		ID:                    it.ID,
		Title:                 it.Title,
		Kind:                  it.Kind,
		Run:                   it.Run,
		Tag:                   it.Tag,
		ReadOnly:              status.ReadOnly,
		Blocked:               it.Blocked,
		Failed:                it.Failed,
		HasWorkflow:           it.Kind == "Story" && len(it.Steps) > 0,
		WaitingForTag:         waitingForTag,
		Step:                  it.Step,
		StepsTotal:            len(it.Steps),
		Accept:                it.Accept,
		Data:                  it.Data,
		AcceptBy:              it.AcceptBy,
		ComplyBy:              it.ComplyBy,
		Admit:                 adm,
		Spec:                  it.SpecDelivery,
		Docs:                  docs,
		ADText:                adText,
		BacklogText:           backlogText,
		SiblingData:           siblingData,
		TestPass:              testPass,
		TestTotal:             testTotal,
		TestScope:             testScope,
		BuildDigest:           buildDigest,
		DeployURL:             deployURL,
		CanConfirmAdmit:       true,
		ModelConfigured:       modelConfigured,
		ModelName:             modelName,
		JavaVueToolchainReady: pipeline.JavaVueToolchainReady(),
		AISpecReady:           specState.specReady,
		AISpecModel:           specState.specModel,
		AIClarifyQuestions:    specState.clarifyQs,
		AIClarifyAnswered:     specState.clarifyAnswered,
		AIClarifyChecked:      specState.clarifyChecked,
		AIClarifyAutoResolved: specState.clarifyAutoResolved,
		AIPlanReady:           specState.planReady,
		AIPlanModel:           specState.planModel,
		LatestClarifySeq:      specState.clarifySeq,
		LatestPlanSeq:         specState.planSeq,
		LatestClarifyAt:       specState.clarifyAt,
		LatestPlanAt:          specState.planAt,
		ReviewVerdict:         reviewVerdict,
		ReviewSummary:         reviewSummary,
		ReviewStale:           reviewStale,
		ReviewRunning:         reviewRunning,
		ReviewStage:           reviewStage,
		ReworkCount:           reworkCount,
		ReworkReason:          reworkReason,
		ReworkRunning:         reworkRunning,
		ReworkStage:           reworkStage,
		StageEvidence:         stageEvidence,
		StageModels: domain.ItemStageModels{
			Prepare: specState.specModel,
			Clarify: specState.clarifyModel,
			Plan:    specState.planModel,
			Build:   reviewModelFromNotes(it.Notes),
		},
		StageInputVersions: domain.ItemStageInputVersions{
			Prepare: inputVer,
			Clarify: inputVer,
			Plan:    inputVer,
			Build:   buildInputVersion(ledger),
			Verify:  verifyInputVersion(ledger),
		},
	})
}

// prepareInputVersion 是 Prepare 与 Clarify 读的那一版输入。
//
// spec.md 依据的是单元当前的 BRD / AD / Backlog 与工作项验收口径：BRD 有版本号就写它，
// 没有 Backlog / BRD 版本就说「单元当前基线」，不编一个版本号出来。
func prepareInputVersion(ledger *itemStatusLedger) string {
	if ledger == nil || ledger.view == nil {
		return ""
	}
	if vs := ledger.view.Versions[domain.Backlog]; len(vs) > 0 {
		return "Backlog " + vs[len(vs)-1].V
	}
	if vs := ledger.view.Versions[domain.AD]; len(vs) > 0 {
		return "AD " + vs[len(vs)-1].V
	}
	return ""
}

// buildInputVersion 是 Build（实现与评审）读的那一版输入：
// 有提交就写提交号（评审与测试都是对着它判的），没有提交时退回代码版本号。
func buildInputVersion(ledger *itemStatusLedger) string {
	if ledger == nil || ledger.view == nil {
		return ""
	}
	if len(ledger.view.Commits) > 0 {
		return "提交 " + ledger.view.Commits[0].No
	}
	if vs := ledger.view.Versions[domain.Code]; len(vs) > 0 {
		return "代码 " + vs[len(vs)-1].V
	}
	return ""
}

// verifyInputVersion 是 Verify 读的那一版输入：验收清单绑定的提交。
// 清单还没出就说判不了（空串），不拿 HEAD 顶替。
func verifyInputVersion(ledger *itemStatusLedger) string {
	if ledger == nil || ledger.view == nil {
		return ""
	}
	if ledger.view.CheckCommit != "" {
		return "验收清单 @ " + ledger.view.CheckCommit
	}
	return ""
}

func itemExecutionEvidence(itemID string, facts []store.Fact) (pass, total int, scope, digest, deployURL string) {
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
		// 非结构化规格交付项进入执行中、已完成、受阻/失败或存在已开始子任务后，同样锁定准入输入不可再改。
		if !s.itemIsUnstarted(r.Context(), c.PBC, v, it) {
			return false, fmt.Errorf("%w：工作项已进入执行或已交付阶段，准入输入已锁定，仅支持查看", errBadRequest)
		}
		if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemInputs, c.Role.String(), payload, condition); err != nil {
			return false, err
		}
	}
	s.publish(c.PBC, "item.admit.inputs", map[string]any{"id": c.ItemID})
	return true, nil
}

// onDefaultGitLabSpecSyncDone 仅供单测等待异步 Spec 同步完成，生产环境恒为 nil。
var onDefaultGitLabSpecSyncDone func(pbc, itemID, action string, synced bool, err error)

// triggerDefaultGitLabSpecSync 在 Spec Kit 过程文档落账后异步将 specs/<item-id>/ 同步到默认托管 GitLab。
// 仅在实例启用默认托管 GitLab 且项目未绑定外部仓库时触发；异步执行并限制 20 秒超时，
// 失败仅记录告警日志，绝不阻塞或影响工作项主接口返回。
func (s *Server) triggerDefaultGitLabSpecSync(pbc, itemID, actor, action string) {
	if s == nil || s.defaultGitLab == nil || strings.TrimSpace(pbc) == "" {
		return
	}
	hook := onDefaultGitLabSpecSyncDone
	if s.storyHasActiveWorktreeBatch(pbc, itemID) || s.unitHasActiveWorktreeBatch(pbc) {
		slog.Info("该 Story 正在 DAG Worktree 批次中，将经由 PR/Merge Queue 合入 main，跳过直推 main",
			"unit", pbc, "story", itemID, "action", action)
		if hook != nil {
			hook(pbc, itemID, action, false, nil)
		}
		return
	}
	msg := fmt.Sprintf("同步工作项 %s Spec 过程文档（%s）", itemID, action)
	go func() {
		var (
			synced  bool
			syncErr error
		)
		defer func() {
			if hook != nil {
				hook(pbc, itemID, action, synced, syncErr)
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		unit, err := s.registeredUnit(ctx, pbc)
		if err != nil {
			syncErr = err
			slog.Warn("自动同步 Spec 过程文档跳过：读取交付单元失败",
				"unit", pbc, "item", itemID, "action", action, "err", err)
			return
		}
		projectRepo, err := s.projectRepoForProject(ctx, unit.Proj)
		if err != nil {
			syncErr = err
			slog.Warn("自动同步 Spec 过程文档跳过：读取项目仓库绑定失败",
				"unit", pbc, "item", itemID, "action", action, "err", err)
			return
		}
		if projectRepo != nil {
			// 项目已绑定外部仓库时，不自动向默认托管 GitLab 或外部仓库推送，由显式交付同步流程负责。
			return
		}
		if s.storyHasActiveWorktreeBatch(pbc, itemID) || s.unitHasActiveWorktreeBatch(pbc) {
			slog.Info("该 Story 正在 DAG Worktree 批次中，将经由 PR/Merge Queue 合入 main，跳过直推 main",
				"unit", pbc, "story", itemID, "action", action)
			return
		}
		if _, err := s.syncUnitRepoInternal(ctx, pbc, actor, msg); err != nil {
			syncErr = err
			slog.Warn("自动同步 Spec 过程文档到默认托管 GitLab 失败（不影响主业务，可稍后手动重试）",
				"unit", pbc, "item", itemID, "action", action, "err", err)
			return
		}
		synced = true
	}()
}

func (s *Server) appendItemNote(ctx context.Context, pbc, actor string, note store.ItemNote) error {
	if strings.TrimSpace(note.Text) == "" {
		return nil
	}
	if _, err := s.Log.Append(ctx, pbc, store.FactItemNote, actor, note); err != nil {
		return err
	}
	s.publish(pbc, "item.note", map[string]any{"id": note.ID, "kind": note.Kind, "action": note.Action})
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

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "\n…（正文过长已截断）"
}

func (s *Server) buildItemPromptContext(ledger *itemStatusLedger, it *store.Item) string {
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
	var b strings.Builder
	fmt.Fprintf(&b, "【当前工作项】\n编号：%s\n标题：%s\n类型：%s / %s\n当前运行状态：%s（第 %d/%d 步）\n",
		it.ID, it.Title, it.Kind, it.Type, it.Run, it.Step, len(it.Steps))
	if len(it.Accept) > 0 {
		b.WriteString("验收口径：\n")
		for _, a := range it.Accept {
			b.WriteString("- " + a + "\n")
		}
	}
	if len(it.Data) > 0 {
		b.WriteString("已声明数据范围：" + strings.Join(it.Data, ", ") + "\n")
	}
	if it.AcceptBy != "" || it.ComplyBy != "" {
		fmt.Fprintf(&b, "验收人：%s；合规背责人：%s\n", it.AcceptBy, it.ComplyBy)
	}
	// 子任务
	var tasks []string
	for _, id := range slices.Sorted(maps.Keys(v.Items)) {
		child := v.Items[id]
		if child != nil && child.Parent == it.ID {
			tasks = append(tasks, fmt.Sprintf("- %s %s（%dpt，负责 %s）", child.ID, child.Title, child.PT, child.Owner))
		}
	}
	if len(tasks) > 0 {
		b.WriteString("\n【关联子任务】\n" + strings.Join(tasks, "\n") + "\n")
	}
	// 项目 BRD
	if projID != "" && len(ledger.registry) > 0 {
		if brd, err := store.ProjectBRD(ledger.registry, projID); err == nil && brd != nil && strings.TrimSpace(brd.Text) != "" {
			b.WriteString("\n【项目 BRD（" + brd.V + "）】\n" + truncateRunes(brd.Text, 3000) + "\n")
		}
	}
	// 单元 AD（严格保留技术栈与架构约束）
	if vs := v.Versions[domain.AD]; len(vs) > 0 {
		lastAD := vs[len(vs)-1]
		if adMD := domain.EffectiveADMarkdown(lastAD, domain.ADMarkdownMeta{UnitID: v.PBC, UnitName: v.Name}); strings.TrimSpace(adMD) != "" {
			b.WriteString("\n【单元 AD 架构设计（" + lastAD.V + "）】\n" + truncateRunes(adMD, 2800) + "\n")
		}
	}
	// 单元已上传交互原型（100% 视觉与交互还原基线）
	if protoMeta, protoVer := latestUploadedHTMLProto(v); protoMeta != nil {
		fmt.Fprintf(&b, "\n【单元已上传交互原型（100%% 还原基线 · 版本 %s）】\n文件名：%s（%s，%d 字节）\n",
			protoVer, protoMeta.FileName, protoMeta.MediaType, protoMeta.Size)
		if s.Pipe != nil && s.Pipe.Store != nil {
			if raw, err := s.Pipe.Store.Get(protoMeta.Digest); err == nil && len(raw) > 0 {
				if summary := summarizePrototypeHTML(raw); summary != "" {
					b.WriteString(summary + "\n")
				}
			}
		}
	}
	// 单元 PRD 与 AT 验收标准摘要
	if vs := v.Versions[domain.PRD]; len(vs) > 0 && strings.TrimSpace(vs[len(vs)-1].MD) != "" {
		b.WriteString("\n【单元 PRD 产品说明（" + vs[len(vs)-1].V + "）】\n" + truncateRunes(vs[len(vs)-1].MD, 1200) + "\n")
	}
	if vs := v.Versions[domain.AT]; len(vs) > 0 && strings.TrimSpace(vs[len(vs)-1].MD) != "" {
		b.WriteString("\n【单元 AT 验收标准（" + vs[len(vs)-1].V + "）】\n" + truncateRunes(vs[len(vs)-1].MD, 1500) + "\n")
	}
	// 显式注入最新的 spec.md、待澄清问题、澄清拍板记录与 plan.md，
	// 避免多轮问答后把关键规格文档挤出窗口，或因 600 字截断丢失第 4 节待澄清问题。
	if len(it.Notes) > 0 {
		lastSpecIdx := -1
		var lastSpec *store.ItemNote
		var lastPlan *store.ItemNote
		for i := range it.Notes {
			n := &it.Notes[i]
			if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_specify" {
				lastSpecIdx = i
				lastSpec = n
			}
			if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_plan" {
				lastPlan = n
			}
		}
		if lastSpec != nil {
			b.WriteString("\n【当前 spec.md】\n" + truncateRunes(lastSpec.Text, 2400) + "\n")
			if len(lastSpec.Questions) > 0 {
				b.WriteString("【待澄清问题清单】\n")
				for i, q := range lastSpec.Questions {
					fmt.Fprintf(&b, "Q%d: %s\n", i+1, q)
				}
			}
		}
		var clarifyAnswers []string
		for i := max(lastSpecIdx+1, 0); i < len(it.Notes); i++ {
			n := it.Notes[i]
			if n.Action == "clarify_answer" || n.Action == "clarify_auto_resolved" || n.Action == "clarify_check" {
				clarifyAnswers = append(clarifyAnswers, truncateRunes(n.Text, 1200))
			}
		}
		if len(clarifyAnswers) > 0 {
			b.WriteString("\n【用户正式澄清拍板】\n" + strings.Join(clarifyAnswers, "\n---\n") + "\n")
		}
		if lastPlan != nil {
			b.WriteString("\n【当前 plan.md】\n" + truncateRunes(lastPlan.Text, 2200) + "\n")
		}

		// 近期协作问答（仅保留真实人工/AI 业务问答，严格过滤历史整改过程日志与系统流水账，防止失败记录污染评审上下文，#IL281F）
		var chatNotes []store.ItemNote
		for _, n := range it.Notes {
			if isExcludedPromptChatAction(n.Action) {
				continue
			}
			chatNotes = append(chatNotes, n)
		}
		if len(chatNotes) > 8 {
			chatNotes = chatNotes[len(chatNotes)-8:]
		}
		if len(chatNotes) > 0 {
			b.WriteString("\n【近期协作对话记录】\n")
			for _, n := range chatNotes {
				fmt.Fprintf(&b, "[%s/%s] %s\n", n.Kind, n.Action, truncateRunes(n.Text, 600))
			}
		}
	}
	return b.String()
}

func isExcludedPromptChatAction(action string) bool {
	switch strings.TrimSpace(action) {
	case "ai_specify", "ai_plan", "ai_review",
		"clarify_answer", "clarify_auto_resolved", "clarify_check",
		"ai_rework_progress", "ai_rework_error", "ai_rework_patched", "ai_rework_limit",
		"review_rework", "run_started", "ai_review_skipped", "ai_error":
		return true
	default:
		return false
	}
}

// buildItemPlanContext 为 STEP 3（Plan）构造上下文，在基础工作项上下文上附加现有代码文件清单与符号大纲，
// 防止 AI 在看不到代码的情况下凭空杜撰内部函数名或字段名（#IL281F）。
func (s *Server) buildItemPlanContext(ledger *itemStatusLedger, it *store.Item) string {
	var b strings.Builder
	b.WriteString(s.buildItemPromptContext(ledger, it))
	if ledger != nil && ledger.view != nil {
		if codeVer, _, ok := reviewResolveCodeSnapshot(ledger.view); ok && len(codeVer.Files) > 0 {
			paths := slices.Sorted(maps.Keys(codeVer.Files))
			fmt.Fprintf(&b, "\n【当前单元现有代码文件清单与符号大纲（版本 %s，共 %d 个文件）】\n文件清单：%s\n",
				codeVer.V, len(paths), strings.Join(paths, "、"))
			if outline := buildRepoSymbolOutline(codeVer.Files, 3500); outline != "" {
				b.WriteString(outline + "\n")
			}
		}
	}
	return b.String()
}

// parseClarifyQuestions 从 AI 生成的 spec.md 中提取「待澄清问题」章节下的问题清单（最多 5 条）。
func parseClarifyQuestions(md string) []string {
	lines := strings.Split(md, "\n")
	inSection := false
	var out []string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		isHeading := strings.HasPrefix(line, "#") ||
			(strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") && len(line) <= 60)
		if isHeading {
			lower := strings.ToLower(line)
			if strings.Contains(line, "待澄清") || strings.Contains(line, "澄清问题") || strings.Contains(lower, "clarif") {
				inSection = true
				continue
			}
			if inSection {
				break
			}
			continue
		}
		if !inSection || line == "" {
			continue
		}
		if m := clarifyItemRe.FindStringSubmatch(line); len(m) == 2 {
			q := strings.TrimSpace(m[1])
			if q != "" && !strings.EqualFold(q, "无") && q != "暂无" {
				out = append(out, q)
				if len(out) >= 5 {
					break
				}
			}
		}
	}
	return out
}

const (
	unitStackGo         = "go"
	unitStackJavaVue    = "java_vue"
	unitStackTypeScript = "typescript"
)

var (
	adGoStackRe        = regexp.MustCompile(`(?i)\bgolang\b|\bgo\s+1\.\d|go\s*单模块|go\s*服务`)
	codeASCIIKeywordRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9_/-]{2,40}`)
)

// detectUnitStack 综合单元 AD 架构声明、现有代码树清单与执行方案判定单元实际技术栈（#IL254H）。
// 判定优先级：
//  1. AD 明确声明 Java / Spring Boot 时优先返回 "java_vue"，保证评审与自动整改仍能识别并拦截“AD 要 Java 但提交仅为 Go 脚手架”的偏离；
//  2. 否则优先依据代码树实际工程清单（backend/pom.xml、pom.xml、go.mod、tsconfig.json、package.json）与 ExecutionPlan 判定；
//  3. 无代码树时再按 AD 关键词区分 Go / TypeScript，未显式声明时默认 "go"。
func detectUnitStack(adText string, files map[string]string, execPlan *domain.ExecutionPlan) string {
	if codegen.IsJavaVueStack(adText) {
		return unitStackJavaVue
	}
	if len(files) > 0 {
		if pipeline.IsJavaVueFiles(files) || strings.TrimSpace(files["pom.xml"]) != "" {
			return unitStackJavaVue
		}
		if strings.TrimSpace(files["go.mod"]) != "" {
			return unitStackGo
		}
		if execPlan != nil || strings.TrimSpace(files["tsconfig.json"]) != "" || strings.TrimSpace(files["package.json"]) != "" {
			return unitStackTypeScript
		}
		hasJava, hasGo, hasTS := false, false, false
		for p := range files {
			switch {
			case strings.HasSuffix(p, ".java"):
				hasJava = true
			case strings.HasSuffix(p, ".go"):
				hasGo = true
			case strings.HasSuffix(p, ".ts"):
				hasTS = true
			}
		}
		switch {
		case hasJava && !hasGo:
			return unitStackJavaVue
		case hasGo:
			return unitStackGo
		case hasTS:
			return unitStackTypeScript
		}
	}
	if execPlan != nil {
		return unitStackTypeScript
	}
	lower := strings.ToLower(strings.TrimSpace(adText))
	if lower != "" {
		if adGoStackRe.MatchString(lower) {
			return unitStackGo
		}
		if strings.Contains(lower, "typescript") || strings.Contains(lower, "node.js") ||
			strings.Contains(lower, "nodejs") || strings.Contains(lower, "node 24") || strings.Contains(lower, "node24") {
			return unitStackTypeScript
		}
	}
	return unitStackGo
}

func itemExecutionPlan(v *store.View, it *store.Item) *domain.ExecutionPlan {
	if it != nil && it.SpecDelivery != nil && it.SpecDelivery.Execution != nil {
		return it.SpecDelivery.Execution
	}
	if v != nil {
		if v.Test != nil && v.Test.Execution != nil {
			return v.Test.Execution
		}
		if len(v.Commits) > 0 && v.Commits[0].Execution != nil {
			return v.Commits[0].Execution
		}
	}
	return nil
}

func unitStackFromView(v *store.View, it *store.Item) string {
	var adText string
	var files map[string]string
	if v != nil {
		if vs := v.Versions[domain.AD]; len(vs) > 0 {
			adText = vs[len(vs)-1].MD
		}
		if vs := v.Versions[domain.Code]; len(vs) > 0 {
			files = vs[len(vs)-1].Files
		}
	}
	return detectUnitStack(adText, files, itemExecutionPlan(v, it))
}

const (
	aiSpecifyInstruction = `你是 i3 交付工作台的 Spec Kit 规格分析师。请严格基于提供的项目 BRD、单元 AD 架构设计、已上传交互原型基线、PRD/AT、当前 User Story 与子任务，用简体中文输出一份结构清晰、可落地的 Markdown 业务规格（spec.md）：
1. 必须包含四个二级标题：
   - ## 1. 业务目标、原型入口与范围（明确本 Story 在已上传交互原型中的页面路由、按钮/表单入口与可见交互，严禁脱离原型另起炉灶）
   - ## 2. 验收场景（Given / When / Then，覆盖主路径、异常校验拦截以及 F5 刷新后从后端恢复持久化状态）
   - ## 3. 100% 原型还原与 AD 架构约束（明确如何原样保留上传原型的 CSS token/布局/双端导航，并严格遵循 AD 声明的技术栈与数据模型，不得擅自替换语言或框架）
   - ## 4. 待澄清问题
2. 在「## 4. 待澄清问题」下，必须用有序列表（1. 2. 3.）提出 2~3 个最关键、文档里尚未写死的业务或技术决策问题，每个问题附带推荐方案，方便用户直接拍板。
3. 禁止编造文档里不存在的接口地址或测试通过数字。整体控制在 1000 字以内。`

	aiPlanInstructionJavaVue = `你是 i3 交付工作台的 Spec Kit 架构与交付规划师。请结合 BRD、AD 架构设计、已上传交互原型基线、已生成的 spec.md、当前单元现有代码符号大纲以及用户澄清回答，用简体中文输出一份可直接指导自动编码、测试、代码评审与部署的 Markdown 方案（plan.md + tasks.md）：
1. 严格遵循四条铁律：
   - **100% 原型还原**：若单元已上传 HTML 原型，前端必须原样保留原型的视觉样式、双端导航与交互细节，只做后端接口与持久化桥接，严禁退化为简陋占位页面；
   - **严格遵循 AD 架构栈与真实数据库落库**：如 AD 声明 Vue 3 + Java Spring Boot 3 + DM8/H2，必须按 ` + "`Controller → Service → Repository`" + ` 三层规划真实 JDBC（` + "`NamedParameterJdbcTemplate`" + `/` + "`TransactionTemplate`" + `）与幂等 SQL 迁移脚本（` + "`db/migration/common/V001__init_schema.sql`" + ` 及增量 ` + "`V00N__*.sql`" + `）、乐观锁（` + "`opt_version`" + ` 冲突返回 409）、` + "`BigDecimal`" + ` 字符串序列化、离线依赖与部署契约（ADDR、listen=、/healthz 含 ` + "`SELECT 1`" + ` DB 探针、/api/v1/meta），**严禁**使用内存 List/Map 或 /tmp/*.json 临时文件替代数据库；
   - **跨版本数据保留红线（不可妥协）**：
     * 禁止生产/主配置使用内存库（如 ` + "`jdbc:h2:mem:`" + `、纯内存 slice/Map 存业务数据）或易失路径（` + "`${java.io.tmpdir}`" + `、` + "`/tmp`" + `、相对工作目录 ` + "`./data`" + `）；持久化路径与数据源统一读取 ` + "`I3_SPEC_DATA_DIR`" + ` / ` + "`I3_DATA_DIR`" + ` / ` + "`DM_JDBC_URL`" + ` / ` + "`DAPR_HTTP_ENDPOINT`" + `；
     * 禁止破坏性 DDL（` + "`DROP TABLE`" + `、` + "`TRUNCATE TABLE`" + `、` + "`DELETE FROM`" + ` 清表重建）；Java 增量表/列变更必须新增有序 ` + "`V00N__*.sql`" + ` 迁移脚本并保持幂等加列；
     * 文档型/JSON 快照或 Dapr State Store 持久化演进必须维护 ` + "`schemaVersion`" + ` 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止静默返回空 Map 或清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；
     * 服务入口必须监听 ` + "`SIGINT`" + `/` + "`SIGTERM`" + ` 优雅停机排空请求（` + "`server.shutdown=graceful`" + `）；
   - **复用既有代码符号**：必须严格复用上方【当前单元现有代码文件清单与符号大纲】中已有的包、类、路由与方法名，仅在确实缺少能力时声明增量类或接口，严禁无故重命名或凭空杜撰必须存在的内部方法签名。
2. 包含四个二级标题：
   - ## 1. 澄清决议采纳
   - ## 2. 原型 100% 还原与技术实现方案（遵循 AD 三层架构与真实 JDBC/SQL 落库）
   - ## 3. 数据模型、SQL 迁移、跨版本数据保留与 REST 接口契约
   - ## 4. 实施任务、自动测试、代码评审与部署验收清单（对齐子任务，写清离线单测/MockMvc 查库断言覆盖点、代码评审检查项、AT 验收打 tag 与 SIT 上线核验步骤）
3. 控制在 1200 字以内，不编造已运行的测试结果。`

	aiPlanInstructionGo = `你是 i3 交付工作台的 Spec Kit 架构与交付规划师。请结合 BRD、AD 架构设计、已上传交互原型基线、已生成的 spec.md、当前单元现有代码符号大纲以及用户澄清回答，用简体中文输出一份可直接指导自动编码、测试、代码评审与部署的 Markdown 方案（plan.md + tasks.md）：
1. 严格遵循四条铁律：
   - **原型与交互对齐**：若单元已上传 HTML 原型或存在 ` + "`web/*`" + ` 静态前端资源，必须保留既有视觉布局与交互体验并接通真实 HTTP 接口，不得退化为占位页面；
   - **严格遵循 AD 与 Go 单模块工程规范**：严格按当前单元 ` + "`go.mod`" + `、` + "`main.go`" + `、` + "`internal/*`" + `、` + "`web/*`" + ` 的 Go 单模块分层结构规划路由、业务逻辑、筛选/校验规则与存储层；持久化严格遵循 AD 声明方案（如 Dapr State Store、MySQL/SQLite 或本地数据目录回退），严禁擅自更换实现语言或强加 AD 未声明的异构框架规范；落实部署契约（` + "`ADDR`" + ` 环境变量监听、stderr 输出 ` + "`listen=`" + `、` + "`GET /healthz`" + ` 探活）；
   - **跨版本数据保留红线（不可妥协）**：
     * 禁止生产/主配置使用内存库（如 ` + "`jdbc:h2:mem:`" + `、纯内存 slice/Map 存业务数据）或易失路径（` + "`${java.io.tmpdir}`" + `、` + "`/tmp`" + `、相对工作目录 ` + "`./data`" + `）；持久化路径统一读取 ` + "`I3_SPEC_DATA_DIR`" + ` / ` + "`I3_DATA_DIR`" + ` / ` + "`DM_JDBC_URL`" + ` / ` + "`DAPR_HTTP_ENDPOINT`" + `；
     * 禁止破坏性 DDL（` + "`DROP TABLE`" + `、` + "`TRUNCATE TABLE`" + `、` + "`DELETE FROM`" + ` 清表重建），关系型表结构演进仅允许幂等增量迁移；
     * 文档型文件存储 / Dapr State Store 持久化演进必须维护 ` + "`schemaVersion`" + ` 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止静默清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；
     * 服务入口必须监听 ` + "`SIGINT`" + `/` + "`SIGTERM`" + ` 优雅停机排空请求；
   - **复用既有代码符号**：必须严格复用上方【当前单元现有代码文件清单与符号大纲】中已有的包、路由、结构体与函数名，仅在确实缺少能力时声明增量函数，严禁无故重命名或凭空杜撰必须存在的内部方法签名。
2. 包含四个二级标题：
   - ## 1. 澄清决议采纳
   - ## 2. Go 单模块技术实现方案（按 AD 分层、路由/筛选逻辑与前端/原型联动）
   - ## 3. 数据模型、跨版本持久化迁移方案与 HTTP 接口契约
   - ## 4. 实施任务、自动测试、代码评审与部署验收清单（对齐子任务，写清 ` + "`go test ./...`" + ` 核心覆盖点、代码评审检查项、AT 验收打 tag 与 SIT 上线核验步骤）
3. 控制在 1200 字以内，不编造已运行的测试结果。`

	aiPlanInstructionTypeScript = `你是 i3 交付工作台的 Spec Kit 架构与交付规划师。请结合 BRD、AD 架构设计、已上传交互原型基线、已生成的 spec.md、当前单元现有代码符号大纲以及用户澄清回答，用简体中文输出一份可直接指导自动编码、测试、代码评审与部署的 Markdown 方案（plan.md + tasks.md）：
1. 严格遵循四条铁律：
   - **原型与交互对齐**：若单元已上传交互原型，前端必须保留既有视觉与交互细节并接通真实后端接口；
   - **严格遵循 AD 与 Node.js 24 + TypeScript 工程规范**：严格按 ` + "`package.json`" + `、` + "`tsconfig.json`" + `、` + "`src/*`" + `、` + "`test/*.test.ts`" + ` 规划分层结构、业务校验与 AD 声明的持久化实现（严禁擅自更换语言或引入离线环境不存在的第三方依赖），并落实部署契约（` + "`ADDR`" + `、` + "`listen=`" + `、` + "`GET /healthz`" + `）；
   - **跨版本数据保留红线（不可妥协）**：
     * 禁止生产/主配置使用内存库（如 ` + "`jdbc:h2:mem:`" + `、纯内存数组/Map 存业务数据）或易失路径（` + "`${java.io.tmpdir}`" + `、` + "`/tmp`" + `、相对工作目录 ` + "`./data`" + `）；持久化路径统一读取 ` + "`I3_SPEC_DATA_DIR`" + ` / ` + "`I3_DATA_DIR`" + ` / ` + "`DM_JDBC_URL`" + ` / ` + "`DAPR_HTTP_ENDPOINT`" + `；
     * 禁止破坏性 DDL（` + "`DROP TABLE`" + `、` + "`TRUNCATE TABLE`" + `、` + "`DELETE FROM`" + ` 清表重建），关系型表结构演进仅允许幂等增量迁移；
     * 文档型文件存储 / Dapr State Store 持久化演进必须维护 ` + "`schemaVersion`" + ` 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止静默清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；
     * 服务入口必须监听 ` + "`SIGINT`" + `/` + "`SIGTERM`" + ` 优雅停机排空请求；
   - **复用既有代码符号**：必须严格复用上方【当前单元现有代码文件清单与符号大纲】中已有的模块、路由与导出函数名，仅在确实缺少能力时声明增量函数，严禁无故重命名或凭空杜撰必须存在的内部方法签名。
2. 包含四个二级标题：
   - ## 1. 澄清决议采纳
   - ## 2. Node.js 24 + TypeScript 技术实现方案（遵循 AD 分层与离线依赖边界）
   - ## 3. 数据模型、跨版本持久化迁移方案与 HTTP 接口契约
   - ## 4. 实施任务、自动测试、代码评审与部署验收清单（对齐子任务，写清 ` + "`tsc`" + ` 编译与 ` + "`node --test`" + ` 覆盖点、代码评审检查项、AT 验收打 tag 与 SIT 上线核验步骤）
3. 控制在 1200 字以内，不编造已运行的测试结果。`

	aiReviewCommonFooter = `
必须严格遵守以下七条评审铁律：
1. **证据权威层级**：` + "`User Story 验收口径 / BRD / AT / AD 架构约束 > 当前可运行代码与真实通过单测 > plan.md 内部命名建议`" + `。严禁拿 ` + "`plan.md`" + ` 中推测的内部函数名或字段名去驳回已经满足验收口径、逻辑自洽且单测通过的真实代码！
2. **先查后判（严禁凭摘录截断误判）**：怀疑某函数、字段、路由、校验或空态逻辑缺失前，**必须先调用 ` + "`search_code`" + ` 或 ` + "`read_file_lines`" + `（及 ` + "`list_files`" + ` / ` + "`get_test_evidence`" + `）查证受审代码快照的真实源码**。确实查不到或超出静态代码判断范围的项归入 ` + "`needsVerification`" + `（判不了），**严禁以「摘录未覆盖 / 判不了」判为「需修改」**！
3. **严禁历史污染**：只评审当前 HEAD/受审代码快照与当前真实测试结果；历史上已失败且被回滚未落盘的整改尝试绝对不构成当前代码编译失败或需修改依据。
4. **阶段定位（测试之后、构建产物之前）**：本评审执行于流水线第 5/7 步（` + "`测试 → AI 代码评审 → 构建产物 → 打 tag`" + `），核心裁决依据是**真实源码 + 当前 commit 的单测通过证据**；当前 commit 尚未执行下一步「构建产物」（因此构建产物 digest 为空）属于正常流程顺序，**严禁**以「尚未执行构建产物 / 缺少当前 commit 构建产物 digest」判为「需修改」或「判不了」！
5. **跨版本数据保留红线与静态高危阻断门禁（一票否决）**：
   - 严禁生产/主配置使用内存库（` + "`jdbc:h2:mem:`" + `、纯内存 slice/Map 存业务数据）或易失路径（` + "`${java.io.tmpdir}`" + `、` + "`/tmp`" + `、相对工作目录 ` + "`./data`" + `）；持久化统一读取 ` + "`I3_SPEC_DATA_DIR`" + ` / ` + "`I3_DATA_DIR`" + ` / ` + "`DM_JDBC_URL`" + ` / ` + "`DAPR_HTTP_ENDPOINT`" + `；
   - 严禁破坏性 DDL（` + "`DROP TABLE`" + `、` + "`TRUNCATE TABLE`" + `、` + "`DELETE FROM`" + ` 清表重建）；
   - 文档型/JSON/Dapr State Store 演进必须维护 ` + "`schemaVersion`" + ` 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止静默返回空 Map 或清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；服务入口必须监听 ` + "`SIGINT`" + `/` + "`SIGTERM`" + ` 优雅停机排空请求；
   - **凡上下文出现【静态数据持久化风险扫描（高危阻断门禁）】检出项，或源码查证命中上述红线者，必须在 ` + "`blockers`" + ` 中给出明确阻断项并将结论判为 ` + "`changes_requested`" + `！**
6. **严分阻塞与建议**：只有确实违反验收口径、触犯跨版本数据保留红线、存在真实编译/单测失败或严重架构缺陷，且给出精确文件名与行号证据的项才可列入 ` + "`blockers`" + `；非阻塞优化一律归入 ` + "`suggestions`" + `。若 ` + "`blockers`" + ` 为空，结论**必须**为 ` + "`pass`" + `（或仅含无法静态判定项时为 ` + "`needs_verification`" + `），并在第 1 节显式写明「结论：通过（可进入构建产物、AT 验收打 tag 与 SIT 部署）」。
7. **结构化输出契约**：Markdown 正文精炼控制在 1500 字以内，**并在报告最末尾附带严格合法的 JSON 注释块**（字段名严格一致）：
<!-- i3-review-json
{"verdict":"pass|changes_requested|needs_verification","summary":"一句话核心结论","blockers":[{"id":"B1","file":"相对路径","symbol":"函数或符号名","lines":"L10-L30","evidence":"真实源码证据","requirement":"对应的 Story/BRD/AT/AD 条款","fix":"最小必改动作","verify":"单测验证点"}],"needsVerification":[],"suggestions":[]}
-->`

	aiReviewInstructionJavaVue = `你是 i3 交付工作台的 Spec Kit 自动代码评审专家（Code Reviewer）。当前阶段位于流水线第 5/7 步「测试之后、构建产物之前」，请严格基于单元 AD 架构、已上传交互原型基线、User Story 验收口径、spec.md / plan.md、当前提交的源码快照与只读查证工具、以及账本中当前提交的真实自动测试证据，用简体中文输出一份客观、有据可查的代码评审报告（review.md）：
1. 必须包含五个二级标题：
   - ## 1. 评审结论（第一行必须明确标出「结论：通过（可进入构建产物、AT 验收打 tag 与 SIT 部署）」、「结论：需修改」或「结论：判不了」，并给出一句话核心依据）
   - ## 2. 原型 100% 还原与 User Story 落点核查（核对是否 100% 保留了上传原型的样式/交互而非占位表单，以及 Story 核心业务与真实数据库持久化是否已实现）
   - ## 3. AD 架构栈、数据源、跨版本数据保留与三层代码质量（必须逐项核查：Controller → Service → Repository 三层分离；真实 spring.datasource 配置与 DM8/H2 兼容且统一读取 I3_SPEC_DATA_DIR / I3_DATA_DIR / DM_JDBC_URL / DAPR_HTTP_ENDPOINT；V001__init_schema.sql 与增量 V00N__*.sql 迁移脚本幂等加列与登记，严禁 DROP TABLE / TRUNCATE TABLE / DELETE FROM 清表重建；TransactionTemplate 事务原子性与 opt_version 乐观锁 409 冲突保护；输入校验与幂等键；是否彻底杜绝生产配置 jdbc:h2:mem:、${java.io.tmpdir}、/tmp/*.json、./data 或内存 List/Map 伪持久化，杜绝 catch 反序列化异常静默返回空 Map 兜底（必须 Fail-Closed 与独立哨兵单次写种子）；部署端口 ADDR、SIGINT/SIGTERM 优雅停机与 /healthz DB 探针契约）
   - ## 4. 自动测试与门禁证据（只引用账本中真实的通过数/总数、已通过单测与测试沙箱，禁止编造数字；只要最新提交 HEAD 锁定的代码版本等于受审 CODE 版本且测试 commit 等于 HEAD，即证据链一致；当前处于测试后、构建产物前，若尚未生成构建产物 digest 属正常流程顺序，严禁因此判「需修改」或「判不了」）
   - ## 5. 改进建议与 SIT 部署核验清单（严格区分阻塞项 blockers 与非阻塞建议 suggestions，给出上线后核验 F5 刷新数据库持久化与接口联调的具体步骤）
2. 评审尺度务实客观：离线自动验收沙箱默认以 H2（MODE=Oracle）运行真库单测，并通过 DM_JDBC_URL / DM_DRIVER_CLASS_NAME 环境变量切换生产达梦 DM8，且 SupervisionApplication 通过 ADDR 环境变量动态绑定监听端口；只要代码已按 AD 落实上述契约、实现当前 User Story 的核心接口/表结构与真实 JDBC MockMvc 单测且全部通过，且未触犯跨版本数据保留红线或静态高危门禁，即满足技术栈与数据源门禁，不要把「离线沙箱未直连物理 DM8 实例」、「尚未进入下一步构建产物」或「未附手工联调截图」当作阻塞退回项（归入第 5 节 SIT 部署核验清单）。` + aiReviewCommonFooter

	aiReviewInstructionGo = `你是 i3 交付工作台的 Spec Kit 自动代码评审专家（Code Reviewer）。当前阶段位于流水线第 5/7 步「测试之后、构建产物之前」，请严格基于单元 AD 架构、已上传交互原型基线（如有）、User Story 验收口径、spec.md / plan.md、当前提交的 Go 源码快照与只读查证工具、以及账本中当前提交的真实自动测试证据，用简体中文输出一份客观、有据可查的代码评审报告（review.md）：
1. 必须包含五个二级标题：
   - ## 1. 评审结论（第一行必须明确标出「结论：通过（可进入构建产物、AT 验收打 tag 与 SIT 部署）」、「结论：需修改」或「结论：判不了」，并给出一句话核心依据）
   - ## 2. 交互/原型落点与 User Story 业务核查（逐条核对本 Story 的核心业务接口、查询筛选/状态流转/校验逻辑、异常边界及前端 ` + "`web/*`" + ` 或原型联动是否在代码中真实实现；怀疑缺失必须先调 ` + "`search_code`" + ` / ` + "`read_file_lines`" + ` 查证）
   - ## 3. AD 架构栈、Go 单模块分层与跨版本持久化质量（严格按 Go 单模块工程与 AD 约定逐项核查：` + "`go.mod`" + `、` + "`main.go`" + `、` + "`internal/*`" + ` 包职责清晰；持久化严格对照 AD 声明方案——如 Dapr State Store、MySQL/SQLite 或本地数据目录回退，统一读取 ` + "`I3_SPEC_DATA_DIR`" + ` / ` + "`I3_DATA_DIR`" + ` / ` + "`DAPR_HTTP_ENDPOINT`" + `，严禁纯内存 slice/Map 存业务数据或 ` + "`/tmp`" + `、` + "`./data`" + ` 易失路径，严禁 ` + "`DROP TABLE`" + `/` + "`TRUNCATE TABLE`" + `/` + "`DELETE FROM`" + ` 清表，文档型存储须维护 ` + "`schemaVersion`" + ` 与向后兼容反序列化、Fail-Closed 报错及独立哨兵单次写种子——严禁以 AD 未声明的异构语言框架或迁移脚本规范作为退回理由；输入校验、错误处理与并发安全；部署端口 ` + "`ADDR`" + `、` + "`listen=`" + `、` + "`SIGINT`" + `/` + "`SIGTERM`" + ` 优雅停机与 ` + "`/healthz`" + ` 探活契约）
   - ## 4. 自动测试与门禁证据（只引用账本中真实的 ` + "`go test`" + ` 通过数/总数、已通过单测与测试沙箱，禁止编造数字；只要最新提交 HEAD 锁定的代码版本等于受审 CODE 版本且测试 commit 等于 HEAD，即证据链一致；当前处于测试后、构建产物前，若尚未生成构建产物 digest 属正常流程顺序，严禁因此判「需修改」或「判不了」）
   - ## 5. 改进建议与 SIT 部署核验清单（严格区分阻塞项 blockers 与非阻塞建议 suggestions，给出上线后核验持久化与接口联调的具体步骤）
2. 评审尺度务实客观：离线自动验收沙箱默认以单测/本地回退模式运行 ` + "`go test`" + `，并在生产/SIT 按环境变量切换 AD 声明的外部存储或 Dapr 边车；只要代码已按 AD 落实 Go 单模块结构、实现当前 User Story 的核心业务接口/筛选/校验逻辑与单测且全部通过，且未触犯跨版本数据保留红线或静态高危门禁，即满足技术栈与持久化门禁，不要把「离线沙箱未直连生产数据库/外部边车」、「尚未进入下一步构建产物」或「未附手工联调截图」当作阻塞退回项（归入第 5 节 SIT 部署核验清单）。` + aiReviewCommonFooter

	aiReviewInstructionTypeScript = `你是 i3 交付工作台的 Spec Kit 自动代码评审专家（Code Reviewer）。当前阶段位于流水线第 5/7 步「测试之后、构建产物之前」，请严格基于单元 AD 架构、已上传交互原型基线（如有）、User Story 验收口径、spec.md / plan.md、当前提交的 TypeScript/Node.js 源码快照与只读查证工具、以及账本中当前提交的真实自动测试证据，用简体中文输出一份客观、有据可查的代码评审报告（review.md）：
1. 必须包含五个二级标题：
   - ## 1. 评审结论（第一行必须明确标出「结论：通过（可进入构建产物、AT 验收打 tag 与 SIT 部署）」、「结论：需修改」或「结论：判不了」，并给出一句话核心依据）
   - ## 2. 交互/原型落点与 User Story 业务核查（逐条核对本 Story 的核心 HTTP 接口、业务校验/筛选/状态逻辑及前端联动是否真实实现；怀疑缺失必须先调 ` + "`search_code`" + ` / ` + "`read_file_lines`" + ` 查证）
   - ## 3. AD 架构栈、TypeScript 分层与跨版本持久化质量（按 Node.js 24 + TypeScript 与 AD 约定逐项核查：` + "`package.json`" + `、` + "`tsconfig.json`" + `、` + "`src/*`" + `、` + "`test/*`" + ` 模块清晰且无未授权离线依赖；持久化严格对齐 AD 声明方案，统一读取 ` + "`I3_SPEC_DATA_DIR`" + ` / ` + "`I3_DATA_DIR`" + ` / ` + "`DAPR_HTTP_ENDPOINT`" + `，严禁纯内存数组/Map 存业务数据或 ` + "`/tmp`" + `、` + "`./data`" + ` 易失路径，严禁 ` + "`DROP TABLE`" + `/` + "`TRUNCATE TABLE`" + `/` + "`DELETE FROM`" + ` 清表，文档型/Dapr State Store 须维护 ` + "`schemaVersion`" + ` 与向后兼容反序列化、Fail-Closed 报错及独立哨兵单次写种子，严禁以 AD 未声明的异构语言框架作为退回理由；输入校验与错误处理；部署端口 ` + "`ADDR`" + `、` + "`listen=`" + `、` + "`SIGINT`" + `/` + "`SIGTERM`" + ` 优雅停机与 ` + "`/healthz`" + ` 契约）
   - ## 4. 自动测试与门禁证据（只引用账本中真实的 ` + "`node --test`" + ` 通过数/总数、已通过单测与测试沙箱，禁止编造数字；只要最新提交 HEAD 锁定的代码版本等于受审 CODE 版本且测试 commit 等于 HEAD，即证据链一致；当前处于测试后、构建产物前，若尚未生成构建产物 digest 属正常流程顺序，严禁因此判「需修改」或「判不了」）
   - ## 5. 改进建议与 SIT 部署核验清单（严格区分阻塞项 blockers 与非阻塞建议 suggestions，给出上线后核验持久化与接口联调的具体步骤）
2. 评审尺度务实客观：离线自动验收沙箱在本地运行 ` + "`tsc`" + ` 与 ` + "`node --test`" + `；只要代码已按 AD 落实 TypeScript 服务结构、实现当前 User Story 的核心业务逻辑与单测且全部通过，且未触犯跨版本数据保留红线或静态高危门禁，即满足技术栈与持久化门禁，不要把「未直连外部生产实例」或「尚未进入下一步构建产物」当作阻塞项。` + aiReviewCommonFooter

	aiChatInstruction = `你是 i3 交付工作台的 Spec Kit 交付协作助理。请基于项目 BRD、AD 架构、已上传交互原型基线、当前工作项状态与近期协作记录，用简洁务实的简体中文直接回答用户的问题或确认用户补充的约束。
- 严格遵守「100% 还原上传原型」与「遵循 AD 文档技术栈」两条铁律；
- 引导用户按 Spec Kit（Specify → Clarify → Plan → Implement/Test → AI 代码评审 → 构建产物 → 验收打 tag → SIT 部署）推进；
- 如果文档或账本缺少证据，直接说明缺什么、需要用户确认什么，不要编造；
- 控制在 320 字以内。`
)

// aiPlanInstructionFor 按单元实际技术栈返回对应的 Plan 系统提示词（#IL254H）。
func aiPlanInstructionFor(stack string) string {
	switch stack {
	case unitStackJavaVue:
		return aiPlanInstructionJavaVue
	case unitStackTypeScript:
		return aiPlanInstructionTypeScript
	default:
		return aiPlanInstructionGo
	}
}

// aiReviewInstructionFor 按单元实际技术栈返回对应的 Code Review 系统提示词（#IL254H）。
func aiReviewInstructionFor(stack string) string {
	switch stack {
	case unitStackJavaVue:
		return aiReviewInstructionJavaVue
	case unitStackTypeScript:
		return aiReviewInstructionTypeScript
	default:
		return aiReviewInstructionGo
	}
}

// isReviewNoiseFile 识别锁文件、构建产物或二进制元数据等不应挤占代码评审/整改预算的文件。
func isReviewNoiseFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	switch base {
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", ".ds_store":
		return true
	}
	low := strings.ToLower(p)
	for _, suf := range []string{".min.js", ".min.css", ".map", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".ico", ".woff", ".woff2", ".ttf", ".pdf"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

// collectCodeContextKeywords 从工作项编号、标题、验收口径、数据范围以及最新 spec.md / plan.md 中提炼检索词（#IL281F）。
// 同时将常见中文需求动词/名词映射到代码中高频英文标识，避免中文 Story 描述在英文 Go/TS 代码里零命中。
func collectCodeContextKeywords(it *store.Item) []string {
	if it == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		k := strings.TrimSpace(raw)
		if k == "" || len([]rune(k)) < 2 {
			return
		}
		low := strings.ToLower(k)
		if seen[low] {
			return
		}
		seen[low] = true
		out = append(out, k)
	}
	add(it.ID)
	for _, d := range it.Data {
		add(d)
	}
	var specPlanParts []string
	var lastSpec, lastPlan string
	for _, n := range it.Notes {
		if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_specify" && strings.TrimSpace(n.Text) != "" {
			lastSpec = n.Text
		}
		if (n.Kind == "ai" || n.Kind == "system") && n.Action == "ai_plan" && strings.TrimSpace(n.Text) != "" {
			lastPlan = n.Text
		}
	}
	if lastSpec != "" {
		specPlanParts = append(specPlanParts, truncateRunes(lastSpec, 1800))
	}
	if lastPlan != "" {
		specPlanParts = append(specPlanParts, truncateRunes(lastPlan, 1800))
	}
	combined := it.ID + "\n" + it.Title + "\n" + strings.Join(it.Accept, "\n") + "\n" + strings.Join(it.Data, "\n") + "\n" + strings.Join(specPlanParts, "\n")
	for _, m := range codeASCIIKeywordRe.FindAllString(combined, 64) {
		low := strings.ToLower(m)
		if low == "http" || low == "https" || low == "json" || low == "true" || low == "false" || low == "null" ||
			low == "given" || low == "when" || low == "then" || low == "story" || low == "spec" || low == "plan" || low == "markdown" {
			continue
		}
		add(m)
	}
	// 将高频中文业务语义映射到 Go / TS / Java / JS 源码中常见的筛选、空态、统计、校验与查询标识。
	zhToCode := []struct {
		zh    string
		terms []string
	}{
		{"筛选", []string{"filter", "query", "status", "state"}},
		{"过滤", []string{"filter", "query"}},
		{"三态", []string{"status", "state", "filter", "all", "pending", "approved", "rejected"}},
		{"状态", []string{"status", "state"}},
		{"部门", []string{"department", "dept"}},
		{"评审", []string{"review", "verdict", "decision"}},
		{"审批", []string{"approve", "reject", "review"}},
		{"驳回", []string{"reject", "return"}},
		{"分页", []string{"page", "limit", "offset"}},
		{"排序", []string{"sort", "order"}},
		{"搜索", []string{"search", "keyword", "query"}},
		{"导出", []string{"export", "csv", "download"}},
		{"校验", []string{"validate", "invalid", "400", "BadRequest"}},
		{"幂等", []string{"idempot", "duplicate"}},
		{"持久化", []string{"store", "save", "state", "dapr"}},
		{"空态", []string{"renderEmpty", "empty", "noData", "placeholder"}},
		{"空列表", []string{"renderEmpty", "empty", "noData"}},
		{"无数据", []string{"renderEmpty", "empty", "noData"}},
		{"暂无", []string{"renderEmpty", "empty"}},
		{"总数", []string{"libraryTotal", "total", "count", "summary"}},
		{"统计", []string{"stats", "summary", "count", "total"}},
		{"卡片", []string{"card", "renderCard", "board"}},
		{"重置", []string{"reset", "clear", "resetFilter"}},
		{"清空", []string{"clear", "reset"}},
	}
	for _, m := range zhToCode {
		if strings.Contains(combined, m.zh) {
			add(m.zh)
			for _, t := range m.terms {
				add(t)
			}
		}
	}
	return out
}

var reviewGenericCodeKeywords = map[string]bool{
	"status": true, "state": true, "store": true, "query": true, "filter": true,
	"data": true, "error": true, "return": true, "index": true, "items": true,
	"all": true, "save": true, "list": true, "get": true, "set": true, "type": true,
	"name": true, "id": true, "review": true, "page": true, "sort": true,
}

func reviewKeywordSpecificity(kw string, docFreq int) int {
	low := strings.ToLower(kw)
	base := 100 / (1 + docFreq)
	if base < 2 {
		base = 2
	}
	if reviewGenericCodeKeywords[low] {
		base = max(1, base/6)
	} else {
		// 驼峰/下划线/带斜杠的具体标识符（如 renderEmpty、libraryTotal、reviewStatus、/api/reviews）显著提权。
		hasUpperAfterFirst := false
		for i, r := range kw {
			if i > 0 && r >= 'A' && r <= 'Z' {
				hasUpperAfterFirst = true
				break
			}
		}
		if hasUpperAfterFirst || strings.ContainsAny(kw, "_/-") {
			base += 45
		} else if len([]rune(kw)) >= 6 {
			base += 15
		}
	}
	return base
}

// extractRelevantCodeExcerpt 为超长源码文件构造「文件头部 + 按非泛词稀缺度打分挑选的关键词窗口」摘录（#IL254H / #IL281F），
// 避免前段泛词（status/state/store）占满前 4 个窗口而漏掉中后段的 renderEmpty / libraryTotal 等关键实现。
func extractRelevantCodeExcerpt(content string, keywords []string, maxRunes int) string {
	trimmed := strings.TrimSpace(content)
	if maxRunes <= 0 {
		return ""
	}
	rs := []rune(trimmed)
	if len(rs) <= maxRunes {
		return trimmed
	}
	if len(keywords) == 0 || maxRunes < 900 {
		return truncateRunes(trimmed, maxRunes)
	}

	lines := strings.Split(trimmed, "\n")
	headBudget := (maxRunes * 50) / 100
	tailBudget := maxRunes - headBudget - 64
	if tailBudget < 300 {
		return truncateRunes(trimmed, maxRunes)
	}

	// 1) 按行累积头部，尽量在完整行处切分，避免截断半行代码。
	var headLines []string
	headRunes := 0
	headEndIdx := 0
	for i, ln := range lines {
		lnRunes := len([]rune(ln)) + 1
		if headRunes+lnRunes > headBudget && len(headLines) > 0 {
			break
		}
		headLines = append(headLines, ln)
		headRunes += lnRunes
		headEndIdx = i + 1
	}
	if headEndIdx >= len(lines) {
		return trimmed
	}

	// 2) 全文统计尾段每个关键词的文档行频，按稀缺度与具体标识权重为所有候选窗口打分（不再遇前 4 个即停）。
	lowerKWs := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		lowerKWs = append(lowerKWs, strings.ToLower(kw))
	}
	docFreq := make([]int, len(lowerKWs))
	lineLower := make([]string, len(lines)-headEndIdx)
	for i := headEndIdx; i < len(lines); i++ {
		low := strings.ToLower(lines[i])
		lineLower[i-headEndIdx] = low
		for kIdx, kw := range lowerKWs {
			if strings.Contains(low, kw) {
				docFreq[kIdx]++
			}
		}
	}
	kwWeights := make([]int, len(lowerKWs))
	for kIdx, kw := range keywords {
		kwWeights[kIdx] = reviewKeywordSpecificity(kw, docFreq[kIdx])
	}

	type scoredAnchor struct {
		line  int
		score int
	}
	var anchors []scoredAnchor
	for i := headEndIdx; i < len(lines); i++ {
		low := lineLower[i-headEndIdx]
		sc := 0
		matched := false
		for kIdx, kw := range lowerKWs {
			if strings.Contains(low, kw) {
				matched = true
				sc += kwWeights[kIdx]
			}
		}
		if !matched {
			continue
		}
		if strings.Contains(low, "func ") || strings.Contains(low, "function ") || strings.Contains(low, "=>") || strings.Contains(low, "class ") {
			sc += 20
		}
		anchors = append(anchors, scoredAnchor{line: i, score: sc})
	}
	if len(anchors) == 0 {
		return truncateRunes(trimmed, maxRunes)
	}

	// 按行得分从高到低挑选最多 4 个互不重叠的紧凑窗口（每窗 ≤20 行），
	// 防止前段高频泛词连片合并成超大窗口并挤掉尾部的 renderEmpty / libraryTotal 等关键实现（#IL281F）。
	slices.SortStableFunc(anchors, func(a, b scoredAnchor) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return a.line - b.line
	})

	type lineWindow struct {
		start int
		end   int
		score int
	}
	var picked []lineWindow
	for _, anc := range anchors {
		if len(picked) >= 4 {
			break
		}
		wStart := max(headEndIdx, anc.line-3)
		wEnd := min(len(lines), anc.line+16)
		overlaps := false
		for _, ex := range picked {
			if anc.line >= ex.start && anc.line < ex.end {
				overlaps = true
				break
			}
			// 邻近窗口不重叠裁剪，保持单窗紧凑。
			if wStart < ex.end && wEnd > ex.start {
				if anc.line < ex.start {
					wEnd = ex.start
				} else {
					wStart = ex.end
				}
			}
		}
		if overlaps || wEnd <= wStart {
			continue
		}
		picked = append(picked, lineWindow{start: wStart, end: wEnd, score: anc.score})
	}

	// 先按得分高优先在 tailBudget 内装入最高价值窗口，再按行号升序输出，保证高价值窗口永不被前段低分窗口挤出预算。
	var chosen []lineWindow
	usedTail := 0
	for _, w := range picked {
		header := fmt.Sprintf("\n…（正文过长已截断，以下为关键词命中片段 L%d-L%d）…\n", w.start+1, w.end)
		seg := strings.Join(lines[w.start:w.end], "\n")
		segRunes := len([]rune(header)) + len([]rune(seg))
		if usedTail+segRunes <= tailBudget {
			chosen = append(chosen, w)
			usedTail += segRunes
			continue
		}
		if len(chosen) == 0 {
			// 至少保留得分最高的第 1 个窗口（按剩余预算截断）。
			chosen = append(chosen, w)
			break
		}
	}
	slices.SortFunc(chosen, func(a, b lineWindow) int {
		return a.start - b.start
	})

	var b strings.Builder
	b.WriteString(strings.Join(headLines, "\n"))
	usedTail = 0
	for _, w := range chosen {
		header := fmt.Sprintf("\n…（正文过长已截断，以下为关键词命中片段 L%d-L%d）…\n", w.start+1, w.end)
		seg := strings.Join(lines[w.start:w.end], "\n")
		segRunes := len([]rune(header)) + len([]rune(seg))
		if usedTail+segRunes > tailBudget {
			rem := tailBudget - usedTail - len([]rune(header))
			if rem < 120 {
				break
			}
			b.WriteString(header)
			b.WriteString(truncateRunes(seg, rem))
			usedTail = tailBudget
			break
		}
		b.WriteString(header)
		b.WriteString(seg)
		usedTail += segRunes
	}
	return b.String()
}

func (s *Server) buildItemCodeReviewContext(ledger *itemStatusLedger, it *store.Item) string {
	var b strings.Builder
	b.WriteString(s.buildItemPromptContext(ledger, it))
	v := ledger.view
	stack := unitStackFromView(v, it)
	b.WriteString("\n【评审证据纪律】\n")
	b.WriteString("本评审位于流水线第 5/7 步「测试之后、构建产物之前」，以真实源码与当前 commit 的单测通过证据为核心裁决；当前 commit 尚未执行下一步「构建产物」（构建产物 digest 为空）属于正常流程顺序，严禁因此判「需修改」或「判不了」。历史上已失败且被回滚未落盘的整改尝试绝对不构成当前代码缺陷，严禁引用历史整改失败日志作为编译失败或需修改的依据。若代码摘录未覆盖目标函数、字段或空态分支，必须先调用 search_code / read_file_lines 查证真实源码后再下结论。\n")
	b.WriteString("\n【当前单元代码与执行证据】\n")
	fmt.Fprintf(&b, "识别工程技术栈：%s\n", stack)
	if len(v.Commits) > 0 {
		h := v.Commits[0]
		digestDesc := h.Digest
		if strings.TrimSpace(digestDesc) == "" {
			digestDesc = "尚未执行构建产物（当前处于测试后、构建产物前，评审通过后进入第 6/7 步构建产物；严禁因此判需修改或判不了）"
		}
		fmt.Fprintf(&b, "最新提交 HEAD：%s（该提交锁定的代码制品版本=CODE %s）；构建产物摘要：%s；tag：%s\n",
			h.No, h.Tree[domain.Code], digestDesc, h.Tag)
	} else {
		b.WriteString("最新提交 HEAD：暂无提交\n")
	}
	if v.Test != nil {
		fmt.Fprintf(&b, "真实测试证据：commit=%s，通过=%d/%d，沙箱=%s，范围=%s\n",
			v.Test.Commit, v.Test.Pass, v.Test.Total, v.Test.Sandbox, v.Test.Scope)
		if len(v.Test.Passed) > 0 {
			shown := v.Test.Passed
			suffix := ""
			if len(shown) > reviewPassedTestsMaxShown {
				shown = shown[:reviewPassedTestsMaxShown]
				suffix = fmt.Sprintf("…（共 %d 个已通过单测）", len(v.Test.Passed))
			}
			fmt.Fprintf(&b, "已通过单测清单（共 %d 个）：%s%s\n", len(v.Test.Passed), strings.Join(shown, "、"), suffix)
		}
		if len(v.Test.Failures) > 0 {
			fmt.Fprintf(&b, "失败单测清单：%s\n", strings.Join(v.Test.Failures, "、"))
		}
	} else {
		b.WriteString("真实测试证据：暂无\n")
	}
	if latestCode, _, ok := reviewResolveCodeSnapshot(v); ok {
		paths := slices.Sorted(maps.Keys(latestCode.Files))
		v4 := latestCode.Files[codegen.V4Receipt] != ""
		if v4 {
			paths = slices.DeleteFunc(paths, func(p string) bool { return strings.HasPrefix(p, ".agents/") || strings.HasPrefix(p, ".specify/") })
			b.WriteString("\nPBC 工程索引已略去内置技能和工具脚本。原型归档只作比对，应用运行入口在 frontend/src。\n")
		}
		fmt.Fprintf(&b, "代码版本：%s（来源：%s，共 %d 个文件）\n文件清单：%s\n",
			latestCode.V, latestCode.Source, len(paths), strings.Join(paths, "、"))
		persistenceRisks := DetectDataPersistenceRisks(latestCode.Files)
		if riskSection := FormatDataPersistenceRisksSection(persistenceRisks); riskSection != "" {
			b.WriteString("\n" + riskSection + "\n")
		}
		if outline := buildRepoSymbolOutline(latestCode.Files, 4500); outline != "" {
			b.WriteString("\n【代码符号大纲（按行号索引，可用 read_file_lines / search_code 精读任意行）】\n")
			b.WriteString(outline + "\n")
		}

		// 按实际技术栈分配采样优先级与预算（#IL254H），避免 Go 的 internal/*.go 或 TS 的 src/*.ts
		// 掉入低字数兜底截断而丢失筛选、校验与持久化逻辑。
		excerptBudget := 24000
		keywords := collectCodeContextKeywords(it)
		included := map[string]bool{}
		appendExcerpt := func(p string, maxRunes int) {
			if included[p] {
				return
			}
			content, ok := latestCode.Files[p]
			if !ok || strings.TrimSpace(content) == "" {
				return
			}
			included[p] = true
			if p == "frontend/index.html" && len(content) > 4000 {
				summary := summarizePrototypeHTML([]byte(content))
				hasBridge := strings.Contains(content, "api/v1/runtime/state")
				hasVueMount := strings.Contains(content, `id="i3-vue-bridge"`)
				fmt.Fprintf(&b, "\n--- 前端原型还原摘要：%s（%d 字节，已 100%% 保留上传原型 HTML/CSS/交互，后端持久化桥接=%t，Vue3挂载=%t）---\n%s\n",
					p, len(content), hasBridge, hasVueMount, summary)
				return
			}
			if excerptBudget <= 0 {
				return
			}
			if maxRunes > excerptBudget {
				maxRunes = excerptBudget
			}
			snip := extractRelevantCodeExcerpt(content, keywords, maxRunes)
			fmt.Fprintf(&b, "\n--- 代码摘录：%s ---\n%s\n", p, snip)
			excerptBudget -= len([]rune(snip))
		}

		// 静态门禁命中的高危文件最高优先摘录，便于评审官直接核查具体行号与上下文（#IL2A1F）。
		for _, risk := range persistenceRisks {
			appendExcerpt(risk.File, 1800)
		}

		switch stack {
		case unitStackJavaVue:
			if v4 {
				for _, p := range []string{"pbc.json", "docs/acceptance/traceability.md", "integrations.yaml", "database/migrations/common/V001__business.sql"} {
					appendExcerpt(p, 1200)
				}
				for _, p := range paths {
					if strings.Contains(p, "/modules/") || strings.HasSuffix(p, "Test.java") {
						appendExcerpt(p, 1500)
					}
				}
			}
			priority := []string{
				"frontend/index.html",
				"frontend/src/App.vue",
				"backend/src/main/java/com/gzw/supervision/SupervisionApplication.java",
				"backend/src/main/resources/application.yml",
				"backend/src/main/resources/db/migration/common/V001__init_schema.sql",
				"backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java",
				"backend/src/main/java/com/gzw/supervision/common/DecimalJsonConfig.java",
				"backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java",
				"backend/src/main/java/com/gzw/supervision/invest/InvestService.java",
				"backend/src/main/java/com/gzw/supervision/invest/InvestController.java",
				"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateRepository.java",
				"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java",
				"backend/src/main/java/com/gzw/supervision/HealthController.java",
				"backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java",
				"backend/pom.xml",
				"main.go",
				"main_test.go",
			}
			// 优先纳入新增的业务类、迁移脚本、前端与 Go 文件（非测试优先于测试），避免看不到本 Story 新写代码。
			for _, p := range paths {
				if !slices.Contains(priority, p) && !strings.HasSuffix(p, "Test.java") && !strings.HasSuffix(p, "_test.go") &&
					(strings.HasSuffix(p, ".sql") || strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".go") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".vue")) {
					appendExcerpt(p, 1800)
				}
			}
			for _, p := range paths {
				if !slices.Contains(priority, p) && (strings.HasSuffix(p, "Test.java") || strings.HasSuffix(p, "_test.go")) {
					appendExcerpt(p, 1400)
				}
			}
			for _, p := range priority {
				appendExcerpt(p, 1200)
			}

		case unitStackTypeScript:
			appendExcerpt("package.json", 800)
			appendExcerpt("tsconfig.json", 600)
			for _, p := range paths {
				if strings.HasPrefix(p, "src/") && (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".js")) && !strings.HasSuffix(p, ".test.ts") {
					appendExcerpt(p, 3000)
				}
			}
			for _, p := range paths {
				if (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".vue")) && !strings.HasSuffix(p, ".test.ts") {
					appendExcerpt(p, 2400)
				}
			}
			for _, p := range paths {
				if strings.HasSuffix(p, ".test.ts") || strings.HasPrefix(p, "test/") {
					appendExcerpt(p, 2000)
				}
			}

		default: // unitStackGo
			appendExcerpt("go.mod", 600)
			appendExcerpt("main.go", 2800)
			// 核心业务 Go 文件（internal/**/*.go 及其他非测试 .go）最高优先并给足 3000 runes 预算。
			for _, p := range paths {
				if strings.HasPrefix(p, "internal/") && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
					appendExcerpt(p, 3200)
				}
			}
			for _, p := range paths {
				if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
					appendExcerpt(p, 2800)
				}
			}
			// 内嵌前端/交互脚本（如 web/app.js）优先于测试文件摘录，便于核对前后端筛选与交互落点。
			appendExcerpt("web/app.js", 2400)
			for _, p := range paths {
				if strings.HasPrefix(p, "web/") && !isReviewNoiseFile(p) &&
					(strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".vue") || strings.HasSuffix(p, ".html")) {
					appendExcerpt(p, 2000)
				}
			}
			appendExcerpt("main_test.go", 2000)
			for _, p := range paths {
				if strings.HasSuffix(p, "_test.go") {
					appendExcerpt(p, 2000)
				}
			}
		}

		for _, p := range paths {
			if !included[p] && !isReviewNoiseFile(p) && excerptBudget > 300 {
				appendExcerpt(p, 800)
			}
		}
	} else {
		b.WriteString("代码版本：暂无已生成代码\n")
	}
	return b.String()
}

func (s *Server) runAIReview(r *http.Request, c reqCtx, ledger *itemStatusLedger, it *store.Item) (int, error) {
	if _, err := s.ensureWorkerEnabled(r.Context(), "x-reviewer", "AI 代码评审"); err != nil {
		return http.StatusBadRequest, err
	}
	if s.WorkerModel == nil {
		return http.StatusServiceUnavailable, fmt.Errorf("尚未配置大模型（需设置 I3_AGENT_API_KEY_FILE），无法执行 AI 代码评审")
	}
	s.setReviewStage(c.PBC, c.ItemID, "正在启动 AI 代码评审，准备源码符号大纲与测试证据…")
	defer s.clearReviewStage(c.PBC, c.ItemID)
	stack := unitStackFromView(ledger.view, it)
	prompt := s.buildItemCodeReviewContext(ledger, it)
	var files map[string]string
	if codeVer, _, ok := reviewResolveCodeSnapshot(ledger.view); ok {
		files = codeVer.Files
	}
	res, err := s.runReviewerToolLoop(r.Context(), c.PBC, c.ItemID, it.Title, stack, prompt, files, ledger.view.Test, func(step int, tools []string) {
		s.setReviewStage(c.PBC, c.ItemID, formatReviewStepStage(step, tools))
	})
	if err != nil {
		if errors.Is(err, ErrWorkerDisabled) {
			return http.StatusBadRequest, err
		}
		return http.StatusBadGateway, fmt.Errorf("调用模型执行代码评审失败：%v", err)
	}
	if err := s.appendItemNote(r.Context(), c.PBC, "ai:"+res.Model, store.ItemNote{
		ID:        c.ItemID,
		Kind:      "ai",
		Action:    "ai_review",
		Stage:     "review",
		Text:      res.Text,
		Model:     res.Model,
		Tokens:    res.Tokens,
		Ms:        res.Ms,
		RequestID: res.RequestID,
		By:        res.Model,
	}); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusOK, nil
}

func (s *Server) runAIPlan(r *http.Request, c reqCtx, ledger *itemStatusLedger, it *store.Item) (int, error) {
	if _, err := s.ensureWorkerEnabled(r.Context(), "x-fe", "Plan 方案规划"); err != nil {
		return http.StatusBadRequest, err
	}
	if s.WorkerModel == nil {
		return http.StatusServiceUnavailable, fmt.Errorf("尚未配置大模型（需设置 I3_AGENT_API_KEY_FILE），无法执行 AI 方案规划")
	}
	rt, finish, err := s.prepareWorkerRun(r.Context(), "x-fe", c.PBC, c.ItemID, "Plan 方案规划", it.Title)
	if err != nil {
		if errors.Is(err, ErrWorkerDisabled) {
			return http.StatusBadRequest, err
		}
		return http.StatusInternalServerError, err
	}
	var (
		planOK     bool
		planTokens int
	)
	defer func() { finish(planOK, planTokens) }()

	stack := unitStackFromView(ledger.view, it)
	prompt := s.buildItemPlanContext(ledger, it)
	sysPrompt := appendWorkerPromptExtra(aiPlanInstructionFor(stack), rt.SystemPromptExtra)
	comp, err := rt.Model.Complete(r.Context(), sysPrompt, prompt)
	if err != nil {
		return http.StatusBadGateway, fmt.Errorf("调用模型生成方案失败：%v", err)
	}
	planTokens = comp.Tokens
	planOK = true
	if err := s.appendItemNote(r.Context(), c.PBC, "ai:"+comp.Model, store.ItemNote{
		ID:        c.ItemID,
		Kind:      "ai",
		Action:    "ai_plan",
		Stage:     "plan",
		Text:      comp.Text,
		Model:     comp.Model,
		Tokens:    comp.Tokens,
		Ms:        comp.Ms,
		RequestID: comp.RequestID,
		By:        comp.Model,
	}); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusOK, nil
}

func (s *Server) writeAssistSnapshot(w http.ResponseWriter, r *http.Request, c reqCtx, extra map[string]any) error {
	ledger, err := s.loadItemStatusLedger(r, c.PBC)
	if err != nil {
		return err
	}
	it := ledger.view.Items[c.ItemID]
	if it == nil {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	eff := s.applyLiveReviewState(c.PBC, effectiveTaskItem(ledger.view, it))
	reviewRunning, reviewStage := s.getReviewState(c.PBC, c.ItemID)
	status := itemStatus(ledger, eff, c)
	guidance := s.buildItemGuidance(r, ledger, eff, status)
	notes := it.Notes
	if notes == nil {
		notes = []store.ItemNote{}
	}
	out := map[string]any{
		"id":            c.ItemID,
		"notes":         notes,
		"guidance":      guidance,
		"reviewRunning": reviewRunning,
		"reviewStage":   reviewStage,
	}
	for k, val := range extra {
		out[k] = val
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// assistItem 是 POST /api/items/{id}/assist：工作项协作对话、AI Spec Kit 推演与「确认准入并立即发起」统一入口。
func (s *Server) assistItem(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	var in struct {
		Action   string   `json:"action"` // note | admit_and_run | ai_specify | clarify_answer | ai_plan | ai_review | review_rework
		Mode     string   `json:"mode"`   // steer | queue
		Text     string   `json:"text"`
		AutoPlan bool     `json:"autoPlan"`
		AutoRun  bool     `json:"autoRun"`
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
		return fmt.Errorf("%w：协作消息不能超过 8 KiB", errBadRequest)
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
		return s.runItemWithHook(w, r, c, func(inst string) {
			_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
				ID: c.ItemID, Kind: "system", Action: "run_started",
				Text: fmt.Sprintf("已确认准入并启动执行（实例 %s），正在按链路推进。", inst),
				By:   "system",
			})
		})

	case "ai_specify":
		if err := c.require(ActBacklog); err != nil {
			return err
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
		if specLocked, reason, _ := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly); specLocked {
			return fmt.Errorf("%w：%s", errBadRequest, reason)
		}
		if _, err := s.ensureWorkerEnabled(r.Context(), "x-ba", "Specify 规格生成"); err != nil {
			return err
		}
		if s.WorkerModel == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "尚未配置大模型（需设置 I3_AGENT_API_KEY_FILE），无法执行 AI 规格推演",
			})
			return nil
		}
		triggerText := text
		if triggerText == "" {
			triggerText = "请基于 BRD、AD 架构和本 Story 生成 Spec Kit 业务规格（spec.md）并提出待澄清问题。"
		}
		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID: c.ItemID, Kind: "user", Mode: mode, Action: "ai_specify", Stage: "specify", Text: triggerText, By: c.Role.String(),
		}); err != nil {
			return err
		}
		rt, finishBA, err := s.prepareWorkerRun(r.Context(), "x-ba", c.PBC, c.ItemID, "Specify 规格生成", it.Title)
		if err != nil {
			return err
		}
		prompt := s.buildItemPromptContext(ledger, it)
		if text != "" {
			prompt += "\n【用户额外要求】\n" + text
		}
		sysPrompt := appendWorkerPromptExtra(aiSpecifyInstruction, rt.SystemPromptExtra)
		comp, err := rt.Model.Complete(r.Context(), sysPrompt, prompt)
		if err != nil {
			finishBA(false, 0)
			modelName := rt.EffectiveModel
			if modelName == "" && s.WorkerModel != nil {
				modelName = s.WorkerModel.Name()
			}
			_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
				ID: c.ItemID, Kind: "system", Action: "ai_error",
				Text: fmt.Sprintf("调用模型 %s 生成规格失败：%v", modelName, err),
				By:   "system",
			})
			writeJSON(w, http.StatusBadGateway, map[string]string{
				"error": fmt.Sprintf("调用模型生成规格失败：%v", err),
			})
			return nil
		}
		finishBA(true, comp.Tokens)
		qs := parseClarifyQuestions(comp.Text)
		if err := s.appendItemNote(r.Context(), c.PBC, "ai:"+comp.Model, store.ItemNote{
			ID:        c.ItemID,
			Kind:      "ai",
			Action:    "ai_specify",
			Stage:     "specify",
			Text:      comp.Text,
			Questions: qs,
			Model:     comp.Model,
			Tokens:    comp.Tokens,
			Ms:        comp.Ms,
			RequestID: comp.RequestID,
			By:        comp.Model,
		}); err != nil {
			return err
		}
		s.triggerDefaultGitLabSpecSync(c.PBC, c.ItemID, c.Role.String(), "ai_specify")
		return s.writeAssistSnapshot(w, r, c, map[string]any{
			"model":     comp.Model,
			"tokens":    comp.Tokens,
			"ms":        comp.Ms,
			"questions": qs,
		})

	case "clarify_answer":
		if err := c.require(ActBacklog); err != nil {
			return err
		}
		if text == "" {
			return fmt.Errorf("%w：请填写你的澄清回答", errBadRequest)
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
		if specLocked, reason, _ := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly); specLocked {
			return fmt.Errorf("%w：%s", errBadRequest, reason)
		}
		_, finishClarify, err := s.prepareWorkerRun(r.Context(), "x-ba", c.PBC, c.ItemID, "Clarify 澄清确认", it.Title)
		if err != nil {
			return err
		}
		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID: c.ItemID, Kind: "user", Mode: mode, Action: "clarify_answer", Stage: "clarify", Text: text, By: c.Role.String(),
		}); err != nil {
			finishClarify(false, 0)
			return err
		}
		finishClarify(true, 0)
		planGenerated := false
		if in.AutoPlan && s.WorkerModel != nil {
			ledger, err := s.loadItemStatusLedger(r, c.PBC)
			if err != nil {
				return err
			}
			if it := ledger.view.Items[c.ItemID]; it != nil {
				if _, err := s.runAIPlan(r, c, ledger, it); err != nil {
					_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
						ID: c.ItemID, Kind: "system", Action: "ai_error",
						Text: fmt.Sprintf("澄清回答已落账，但自动调用模型生成方案失败：%v（可稍后重试「AI 生成方案与任务」）", err),
						By:   "system",
					})
				} else {
					planGenerated = true
				}
			}
		}
		syncAction := "clarify_answer"
		if planGenerated {
			syncAction = "clarify_answer+ai_plan"
		}
		s.triggerDefaultGitLabSpecSync(c.PBC, c.ItemID, c.Role.String(), syncAction)
		return s.writeAssistSnapshot(w, r, c, map[string]any{"planGenerated": planGenerated})

	case "ai_plan":
		if err := c.require(ActBacklog); err != nil {
			return err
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
		if specLocked, reason, _ := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly); specLocked {
			return fmt.Errorf("%w：%s", errBadRequest, reason)
		}
		if text != "" {
			if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
				ID: c.ItemID, Kind: "user", Mode: mode, Action: "ai_plan", Stage: "plan", Text: text, By: c.Role.String(),
			}); err != nil {
				return err
			}
			ledger, err = s.loadItemStatusLedger(r, c.PBC)
			if err != nil {
				return err
			}
			it = ledger.view.Items[c.ItemID]
		}
		if code, err := s.runAIPlan(r, c, ledger, it); err != nil {
			if code == http.StatusServiceUnavailable || code == http.StatusBadGateway {
				writeJSON(w, code, map[string]string{"error": err.Error()})
				return nil
			}
			return err
		}
		s.triggerDefaultGitLabSpecSync(c.PBC, c.ItemID, c.Role.String(), "ai_plan")
		return s.writeAssistSnapshot(w, r, c, map[string]any{"planGenerated": true})

	case "ai_review":
		if err := c.require(ActBacklog); err != nil {
			return err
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
		if _, _, reviewLocked := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly); reviewLocked {
			return fmt.Errorf("%w：该工作项已打 tag/已发布或正在执行中，暂不可重新运行 AI 代码评审", errBadRequest)
		}
		if text != "" {
			if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
				ID: c.ItemID, Kind: "user", Mode: mode, Action: "ai_review", Stage: "review", Text: text, By: c.Role.String(),
			}); err != nil {
				return err
			}
			ledger, err = s.loadItemStatusLedger(r, c.PBC)
			if err != nil {
				return err
			}
			it = ledger.view.Items[c.ItemID]
		}
		if code, err := s.runAIReview(r, c, ledger, it); err != nil {
			if code == http.StatusServiceUnavailable || code == http.StatusBadGateway {
				writeJSON(w, code, map[string]string{"error": err.Error()})
				return nil
			}
			return err
		}
		s.triggerDefaultGitLabSpecSync(c.PBC, c.ItemID, c.Role.String(), "ai_review")
		return s.writeAssistSnapshot(w, r, c, map[string]any{"reviewGenerated": true})

	case "ai_rework":
		if err := c.require(ActBacklog); err != nil {
			return err
		}
		if err := c.require(ActBuild); err != nil {
			return err
		}
		if _, err := s.ensureWorkerEnabled(r.Context(), "x-fe", "AI 自动修复"); err != nil {
			return err
		}
		if s.WorkerModel == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "尚未配置大模型（需设置 I3_AGENT_API_KEY_FILE），无法启动 AI 研发自动整改",
			})
			return nil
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
		if _, _, reviewLocked := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly); reviewLocked {
			return fmt.Errorf("%w：该工作项已打 tag/已发布或正在执行中，暂不可启动 AI 自动整改", errBadRequest)
		}
		if !s.tryBeginRework(c.PBC, c.ItemID, "AI 研发已接单，正在准备按评审意见自动修改代码…") {
			return fmt.Errorf("%w：该工作项已在执行 AI 自动整改闭环，请稍候查看进度", errBadRequest)
		}
		_, latestReviewSummary, _, prevReworkCount, _ := reviewLoopStateFromFacts(it.ID, ledger.facts, it.Notes)
		round := prevReworkCount + 1
		reworkReason := text
		switch {
		case reworkReason != "" && latestReviewSummary != "":
			reworkReason = fmt.Sprintf("第 %d 轮交回 AI 研发自动整改：%s（评审摘要：%s）", round, reworkReason, latestReviewSummary)
		case reworkReason != "":
			reworkReason = fmt.Sprintf("第 %d 轮交回 AI 研发自动整改：%s", round, reworkReason)
		case latestReviewSummary != "":
			reworkReason = fmt.Sprintf("第 %d 轮交回 AI 研发自动整改：%s", round, latestReviewSummary)
		default:
			reworkReason = fmt.Sprintf("第 %d 轮交回 AI 研发按评审意见自动整改并复审", round)
		}
		if it.Run != "blocked" {
			if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemBlocked, c.Role.String(), map[string]any{
				"id":     c.ItemID,
				"reason": reworkReason,
				"by":     c.Role.String(),
			}); err != nil {
				s.clearReworkState(c.PBC, c.ItemID)
				return err
			}
		}
		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID: c.ItemID, Kind: "user", Mode: mode, Action: "review_rework", Stage: "implement",
			Text: reworkReason, By: c.Role.String(),
		}); err != nil {
			s.clearReworkState(c.PBC, c.ItemID)
			return err
		}
		s.publish(c.PBC, "item.blocked", map[string]any{"id": c.ItemID, "reason": reworkReason})
		go s.runAutonomousAIReworkLoop(c.PBC, c.ItemID, c.Role.String(), text)
		return s.writeAssistSnapshot(w, r, c, map[string]any{
			"aiReworkStarted": true,
			"reworkRound":     round,
		})

	case "review_rework":
		if err := c.require(ActBacklog); err != nil {
			return err
		}
		if in.AutoRun {
			if err := c.require(ActBuild); err != nil {
				return err
			}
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
		if _, _, reviewLocked := domain.ComputeSpecLock(it.Run, it.Tag, isItemWaitingForTag(it, status), status.ReadOnly); reviewLocked {
			return fmt.Errorf("%w：该工作项已打 tag/已发布或正在执行中，无法交回研发整改", errBadRequest)
		}
		_, latestReviewSummary, _, prevReworkCount, _ := reviewLoopStateFromFacts(it.ID, ledger.facts, it.Notes)
		round := prevReworkCount + 1
		reworkReason := text
		switch {
		case reworkReason != "" && latestReviewSummary != "":
			reworkReason = fmt.Sprintf("第 %d 轮评审打回整改：%s（评审摘要：%s）", round, reworkReason, latestReviewSummary)
		case reworkReason != "":
			reworkReason = fmt.Sprintf("第 %d 轮评审打回整改：%s", round, reworkReason)
		case latestReviewSummary != "":
			reworkReason = fmt.Sprintf("第 %d 轮评审打回整改：%s", round, latestReviewSummary)
		default:
			reworkReason = fmt.Sprintf("第 %d 轮 AI 代码评审需修改，已交回研发整改并待复审", round)
		}
		// 1) 落 item.blocked 事实：将状态从待打 tag（waiting/verified）显式退回至研发整改态（blocked），
		//    解除只读锁定并同步 Backlog 与子 Task 状态，保证账本重放与审计链路完整。
		if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemBlocked, c.Role.String(), map[string]any{
			"id":     c.ItemID,
			"reason": reworkReason,
			"by":     c.Role.String(),
		}); err != nil {
			return err
		}
		// 2) 落 review_rework 协作记录，供研发对照整改清单修复并随 audit.md 同步到 GitLab。
		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID:     c.ItemID,
			Kind:   "user",
			Mode:   mode,
			Action: "review_rework",
			Stage:  "implement",
			Text:   reworkReason,
			By:     c.Role.String(),
		}); err != nil {
			return err
		}
		s.publish(c.PBC, "item.blocked", map[string]any{"id": c.ItemID, "reason": reworkReason})
		s.triggerDefaultGitLabSpecSync(c.PBC, c.ItemID, c.Role.String(), "review_rework")
		if in.AutoRun {
			return s.runItemWithHook(w, r, c, func(inst string) {
				_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
					ID:     c.ItemID,
					Kind:   "system",
					Action: "run_started",
					Stage:  "implement",
					Text:   fmt.Sprintf("已交回研发整改（第 %d 轮）并启动新一轮交付执行（实例 %s），完成后请运行 AI 代码复审。", round, inst),
					By:     "system",
				})
			})
		}
		return s.writeAssistSnapshot(w, r, c, map[string]any{
			"handedBack":  true,
			"reworkRound": round,
		})

	case "note":
		if err := c.require(ActBacklog); err != nil {
			return err
		}
		if text == "" {
			return fmt.Errorf("%w：请输入要补充或沟通的内容", errBadRequest)
		}
		ledgerBefore, err := s.loadItemStatusLedger(r, c.PBC)
		if err != nil {
			return err
		}
		itBefore := ledgerBefore.view.Items[c.ItemID]
		if itBefore == nil {
			return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
		}
		statusBefore := itemStatus(ledgerBefore, itBefore, c)
		specLockedBefore, _, _ := domain.ComputeSpecLock(itBefore.Run, itBefore.Tag, isItemWaitingForTag(itBefore, statusBefore), statusBefore.ReadOnly)

		if err := s.appendItemNote(r.Context(), c.PBC, c.Role.String(), store.ItemNote{
			ID: c.ItemID, Kind: "user", Mode: mode, Action: "note", Text: text, By: c.Role.String(),
		}); err != nil {
			return err
		}

		inputsUpdated := false
		// 仅未锁定的工作项才允许通过行内格式自动提取并回写准入字段；已锁定的工作项只保留纯问答与验收留痕。
		if !specLockedBefore {
			parsedData, parsedAcceptBy, parsedComplyBy := parseInlineAssistInputs(text)
			if len(parsedData) > 0 || parsedAcceptBy != "" || parsedComplyBy != "" {
				if updated, err := s.applyItemInputs(r, c, nil, parsedData, parsedAcceptBy, parsedComplyBy); err == nil {
					inputsUpdated = updated
				}
			}
		}

		ledger, err := s.loadItemStatusLedger(r, c.PBC)
		if err != nil {
			return err
		}
		it := ledger.view.Items[c.ItemID]
		status := itemStatus(ledger, it, c)
		guidance := s.buildItemGuidance(r, ledger, it, status)

		if s.WorkerModel != nil {
			rt, finishNote, prepErr := s.prepareWorkerRun(r.Context(), "x-ba", c.PBC, c.ItemID, "Clarify 协作答疑", text)
			if prepErr != nil {
				if errors.Is(prepErr, ErrWorkerDisabled) {
					return prepErr
				}
				_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
					ID: c.ItemID, Kind: "system", Action: "reply",
					Text: fmt.Sprintf("消息已记录到账本，但调度平台员工失败（%v）。%s", prepErr, buildAssistReply(it, guidance, inputsUpdated)),
					By:   "system",
				})
				return s.writeAssistSnapshot(w, r, c, map[string]any{"inputsUpdated": inputsUpdated})
			}
			prompt := s.buildItemPromptContext(ledger, it)
			if guidance.PendingDecision != nil {
				prompt += fmt.Sprintf("\n【当前卡点阶段】%s：%s（%s）\n",
					guidance.PendingDecision.Stage, guidance.PendingDecision.Title, guidance.PendingDecision.Summary)
			} else if guidance.SpecLocked {
				prompt += "\n【当前状态提示】" + guidance.SpecLockedReason + "（仅解答疑问或记录验收意见，不要引导用户修改已锁定的 Spec。）\n"
			}
			prompt += "\n【用户最新发言】\n" + text
			if inputsUpdated {
				prompt += "\n（系统已从该消息提取并保存了准入字段到账本。）"
			}
			sysPrompt := appendWorkerPromptExtra(aiChatInstruction, rt.SystemPromptExtra)
			comp, aiErr := rt.Model.Complete(r.Context(), sysPrompt, prompt)
			if aiErr == nil {
				finishNote(true, comp.Tokens)
				if err := s.appendItemNote(r.Context(), c.PBC, "ai:"+comp.Model, store.ItemNote{
					ID:        c.ItemID,
					Kind:      "ai",
					Action:    "reply",
					Text:      comp.Text,
					Model:     comp.Model,
					Tokens:    comp.Tokens,
					Ms:        comp.Ms,
					RequestID: comp.RequestID,
					By:        comp.Model,
				}); err != nil {
					return err
				}
			} else {
				finishNote(false, 0)
				modelName := rt.EffectiveModel
				if modelName == "" && s.WorkerModel != nil {
					modelName = s.WorkerModel.Name()
				}
				_ = s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
					ID: c.ItemID, Kind: "system", Action: "reply",
					Text: fmt.Sprintf("消息已记录到账本，但调用模型 %s 失败（%v）。%s", modelName, aiErr, buildAssistReply(it, guidance, inputsUpdated)),
					By:   "system",
				})
			}
		} else {
			reply := buildAssistReply(it, guidance, inputsUpdated) + "（当前未配置大模型，以上为确定性规则引导。）"
			if err := s.appendItemNote(r.Context(), c.PBC, "system", store.ItemNote{
				ID: c.ItemID, Kind: "system", Action: "reply", Text: reply, By: "system",
			}); err != nil {
				return err
			}
		}
		return s.writeAssistSnapshot(w, r, c, map[string]any{"inputsUpdated": inputsUpdated})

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
			parts = append(parts, fmt.Sprintf("当前仍处于「准入预检」：%s。", d.Title))
		case "ai_clarify":
			parts = append(parts, fmt.Sprintf("当前处于「AI Clarify 澄清」：%s。", d.Title))
		case "ai_plan_ready":
			parts = append(parts, "业务澄清已记录，可点击「AI 生成方案与任务」继续。")
		case "clarification":
			parts = append(parts, fmt.Sprintf("当前暂停在「Clarify 澄清」（%d 项待澄清）。", len(d.Questions)))
		case "plan_review":
			parts = append(parts, "当前暂停在「Plan & Tasks 方案确认」。")
		case "plan_revise":
			parts = append(parts, "方案已退回，请调整后重出方案。")
		case "rework_running":
			parts = append(parts, "AI 研发正在自动修改代码、编译测试并等待复审通过。")
		case "review_rework":
			parts = append(parts, "AI 代码评审结论为「需修改」，请先交回研发整改并重跑复审，暂不进入验收打 tag。")
		case "rework_pending":
			parts = append(parts, "已交回研发整改，请修改源码保存草稿后重新发起交付执行。")
		case "review_recheck":
			parts = append(parts, "整改重跑已完成，请点击「立即 AI 代码复审」验证问题已关闭。")
		case "tag":
			parts = append(parts, "机器步骤已跑完，可前往「验证」页确认验收并打 tag 进发布池。")
		case "intervene":
			parts = append(parts, "上一轮执行受阻或失败，排查后可重新发起。")
		}
	} else if it.Run == "running" {
		parts = append(parts, "当前工作项正在执行中，补充说明已留痕。")
	} else if it.Tag != "" || it.Run == "tagged" || it.Run == "published" {
		parts = append(parts, fmt.Sprintf("该工作项已打 tag（%s），后续变更请新建工作项。", it.Tag))
	} else {
		parts = append(parts, "当前准入条件已满足，可以直接发起执行或使用 AI 生成 Spec 规格。")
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
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	projByID := make(map[string]store.ProjectRow, len(pv.Projects))
	for _, p := range pv.Projects {
		projByID[p.ID] = p
	}

	todos := make([]itemDecisionTodo, 0)
	for _, u := range units.Units {
		if _, removed := units.Removed[u.ID]; u.ID == "" || removed {
			continue
		}
		if checkProjectAccess(pv, u.Proj, c, false) != nil {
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
