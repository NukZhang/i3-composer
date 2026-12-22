package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	defaultWorkerHistoryLimit = 50
	maxWorkerHistoryLimit     = 200
	workerHistoryDedupWindow  = 15 * time.Second
	workerHistoryCacheTTL     = 5 * time.Second
)

// workerHistoryCacheEntry 缓存既有单元账本的回溯扫描结果与单元名称映射。
// GET /api/workers/activity 高频轮询时命中 5s 轻量缓存，避免重复全量扫描 Redis；
// 任意本地账本追加或员工任务结束时主动失效缓存，确保新记录立即可见。
type workerHistoryCacheEntry struct {
	loadedAt  time.Time
	byAgent   map[string][]domain.WorkerRunRecord
	unitNames map[string]string
}

func (s *Server) invalidateWorkerHistoryCache() {
	if s == nil {
		return
	}
	s.workerHistoryMu.Lock()
	s.workerHistoryCache = nil
	s.workerHistoryMu.Unlock()
}

// loadWorkerBackfill 回溯扫描已注册交付单元账本，提取升级前已发生的历史执行事实。
// useCache 为 true 时允许复用 5s 内的缓存结果（用于 /api/workers/activity 轮询）；
// 为 false 时强制实时读取（用于 /api/workers/{id}/history 详情查询）。
func (s *Server) loadWorkerBackfill(ctx context.Context, useCache bool) (map[string][]domain.WorkerRunRecord, map[string]string) {
	if s == nil || s.Log == nil {
		return nil, nil
	}
	if useCache {
		s.workerHistoryMu.Lock()
		c := s.workerHistoryCache
		s.workerHistoryMu.Unlock()
		if c != nil && time.Since(c.loadedAt) <= workerHistoryCacheTTL {
			return c.byAgent, c.unitNames
		}
	}

	uv, err := s.loadUnits(ctx)
	if err != nil {
		slog.Warn("回溯平台员工历史时读取单元登记失败", "err", err)
		return nil, nil
	}
	unitNames := make(map[string]string, len(uv.Units))
	byAgent := make(map[string][]domain.WorkerRunRecord, len(domain.PlatformWorkerIDs))
	seenUnits := make(map[string]bool, len(uv.Units))

	for _, u := range uv.Units {
		uid := strings.TrimSpace(u.ID)
		if uid == "" || seenUnits[uid] || isEventsLedger(uid) ||
			uid == unitsLog || uid == agentsLog || uid == releasesLog ||
			uid == projectsLog || uid == itemNumbersLog {
			continue
		}
		seenUnits[uid] = true
		unitNames[uid] = strings.TrimSpace(u.Name)

		facts, err := s.Log.Load(ctx, uid)
		if err != nil {
			slog.Warn("回溯单元账本事实失败，已跳过该单元", "unit", uid, "err", err)
			continue
		}
		for _, f := range facts {
			if rec, ok := extractBackfillWorkerRun(u, f); ok {
				byAgent[rec.AgentID] = append(byAgent[rec.AgentID], rec)
			}
		}
	}

	s.workerHistoryMu.Lock()
	s.workerHistoryCache = &workerHistoryCacheEntry{
		loadedAt:  time.Now(),
		byAgent:   byAgent,
		unitNames: unitNames,
	}
	s.workerHistoryMu.Unlock()
	return byAgent, unitNames
}

// extractBackfillWorkerRun 将单个交付单元账本的历史事实映射为平台员工执行记录（source="backfill"）。
// 仅提取真实业务执行产出，排除演示种子（actor=seed / opId=seed/...）与纯人类/系统提示消息。
func extractBackfillWorkerRun(u store.Unit, f store.Fact) (domain.WorkerRunRecord, bool) {
	if strings.EqualFold(strings.TrimSpace(f.Actor), "seed") ||
		strings.HasPrefix(strings.TrimSpace(f.OpID), "seed/") {
		return domain.WorkerRunRecord{}, false
	}

	unitID := strings.TrimSpace(u.ID)
	unitName := strings.TrimSpace(u.Name)
	runID := fmt.Sprintf("backfill-%s-%d", unitID, f.Seq)

	switch f.Type {
	case store.FactItemNote:
		var note store.ItemNote
		if err := json.Unmarshal(f.Payload, &note); err != nil {
			return domain.WorkerRunRecord{}, false
		}
		// 人类触发或澄清回复消息不是平台员工的执行记录。
		if strings.EqualFold(strings.TrimSpace(note.Kind), "user") {
			return domain.WorkerRunRecord{}, false
		}
		action := strings.TrimSpace(note.Action)
		stage := strings.TrimSpace(note.Stage)
		by := strings.TrimSpace(note.By)
		model := strings.TrimSpace(note.Model)
		isSystemHint := strings.EqualFold(by, "system") && model == ""

		var agentID, stageLabel string
		switch {
		case action == "ai_plan":
			if isSystemHint {
				return domain.WorkerRunRecord{}, false
			}
			agentID = "x-fe"
			stageLabel = "Plan 方案规划"
		case action == "ai_rework_patched":
			agentID = "x-fe"
			stageLabel = "AI 自动修复"
		case action == "ai_review":
			if isSystemHint {
				return domain.WorkerRunRecord{}, false
			}
			agentID = "x-reviewer"
			stageLabel = "AI 代码评审"
		case action == "ai_specify":
			if isSystemHint {
				return domain.WorkerRunRecord{}, false
			}
			agentID = "x-ba"
			stageLabel = "Specify 规格生成"
		case action == "clarify_auto_resolved":
			agentID = "x-ba"
			stageLabel = "Clarify 澄清收敛"
		case stage == "specify" || stage == "clarify":
			if action == "ai_error" || isSystemHint {
				return domain.WorkerRunRecord{}, false
			}
			agentID = "x-ba"
			if stage == "specify" {
				stageLabel = "Specify 规格生成"
			} else {
				stageLabel = "Clarify 澄清收敛"
			}
		default:
			return domain.WorkerRunRecord{}, false
		}

		tokens := note.Tokens
		if tokens < 0 {
			tokens = 0
		}
		durationMs := note.Ms
		if durationMs < 0 {
			durationMs = 0
		}
		finishedAt := factTimestamp(f.At, note.At)
		startedAt := deriveStartedAt(finishedAt, durationMs)
		return domain.WorkerRunRecord{
			RunID:      runID,
			AgentID:    agentID,
			Unit:       unitID,
			UnitName:   unitName,
			StoryID:    strings.TrimSpace(note.ID),
			Stage:      stageLabel,
			Detail:     summarizeWorkerNoteDetail(note.Text, stageLabel),
			Model:      model,
			Success:    true,
			Tokens:     tokens,
			DurationMs: durationMs,
			StartedAt:  startedAt,
			FinishedAt: finishedAt,
			Source:     domain.WorkerRunSourceBackfill,
		}, true

	case store.FactTestRun:
		var p store.TestResult
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return domain.WorkerRunRecord{}, false
		}
		success := len(p.Failures) == 0 && p.Pass == p.Total
		var detail string
		if success {
			detail = fmt.Sprintf("测试通过 %d/%d", p.Pass, p.Total)
		} else {
			detail = fmt.Sprintf("测试未通过 %d/%d（失败 %d 项）", p.Pass, p.Total, len(p.Failures))
		}
		if commit := strings.TrimSpace(p.Commit); commit != "" {
			detail += " · 提交 " + commit
		}
		return domain.WorkerRunRecord{
			RunID:      runID,
			AgentID:    "x-qa",
			Unit:       unitID,
			UnitName:   unitName,
			StoryID:    strings.TrimSpace(p.ItemID),
			Stage:      "测试执行",
			Detail:     truncateWorkerDetail(detail),
			Success:    success,
			FinishedAt: factTimestamp(f.At, p.At),
			Source:     domain.WorkerRunSourceBackfill,
		}, true

	case store.FactCheckAIReviewed:
		var p store.CheckAIReviewBatch
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return domain.WorkerRunRecord{}, false
		}
		detail := fmt.Sprintf("AI 预审 %d 条验收清单", len(p.Reviews))
		if commit := strings.TrimSpace(p.Commit); commit != "" {
			detail += " · 提交 " + commit
		}
		return domain.WorkerRunRecord{
			RunID:      runID,
			AgentID:    "x-qa",
			Unit:       unitID,
			UnitName:   unitName,
			Stage:      "验证页 AI 预审",
			Detail:     truncateWorkerDetail(detail),
			Model:      strings.TrimSpace(p.Model),
			Success:    true,
			FinishedAt: factTimestamp(f.At, p.At),
			Source:     domain.WorkerRunSourceBackfill,
		}, true

	case store.FactBuildSucceeded:
		var p struct {
			ID     string `json:"id"`
			Commit string `json:"commit"`
			Digest string `json:"digest"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return domain.WorkerRunRecord{}, false
		}
		// 真实流水线构建（wf.ActBuild）自 v3.2 起始终携带工作项 id；
		// 无 id 的 build.succeeded 属于基线/预置产物夹具，不作为员工交付执行流水回溯。
		storyID := strings.TrimSpace(p.ID)
		if storyID == "" {
			return domain.WorkerRunRecord{}, false
		}
		detail := "构建产物"
		if commit := strings.TrimSpace(p.Commit); commit != "" {
			detail = "构建提交 " + commit
		}
		if digest := strings.TrimSpace(p.Digest); digest != "" {
			short := digest
			if len(short) > 19 {
				short = short[:19]
			}
			detail += " · " + short
		}
		return domain.WorkerRunRecord{
			RunID:      runID,
			AgentID:    "x-ops",
			Unit:       unitID,
			UnitName:   unitName,
			StoryID:    storyID,
			Stage:      "构建产物",
			Detail:     truncateWorkerDetail(detail),
			Success:    true,
			FinishedAt: strings.TrimSpace(f.At),
			Source:     domain.WorkerRunSourceBackfill,
		}, true

	case store.FactDeploySucceeded:
		var d store.Deploy
		if err := json.Unmarshal(f.Payload, &d); err != nil {
			return domain.WorkerRunRecord{}, false
		}
		storyID := strings.TrimSpace(d.ID)
		// 项目级发布批次写入的 deploy.succeeded 使用 "release"/"rollback" 占位，不是 Story ID，
		// 归一为空以对齐 prepareWorkerRun 的 storyId="" 并使 15 秒去重窗口精确命中。
		if strings.EqualFold(storyID, "release") || strings.EqualFold(storyID, "rollback") {
			storyID = ""
		}
		parts := []string{}
		if env := strings.TrimSpace(d.Env); env != "" {
			parts = append(parts, env+" 部署")
		} else {
			parts = append(parts, "SIT 部署")
		}
		if tag := strings.TrimSpace(d.Tag); tag != "" {
			parts = append(parts, tag)
		} else if commit := strings.TrimSpace(d.Commit); commit != "" {
			parts = append(parts, "提交 "+commit)
		}
		if u := strings.TrimSpace(d.URL); u != "" {
			parts = append(parts, u)
		}
		return domain.WorkerRunRecord{
			RunID:      runID,
			AgentID:    "x-ops",
			Unit:       unitID,
			UnitName:   unitName,
			StoryID:    storyID,
			Stage:      "SIT 部署",
			Detail:     truncateWorkerDetail(strings.Join(parts, " · ")),
			Success:    true,
			FinishedAt: factTimestamp(f.At, d.At),
			Source:     domain.WorkerRunSourceBackfill,
		}, true

	default:
		return domain.WorkerRunRecord{}, false
	}
}

// mergeWorkerAgentHistory 合并单名平台员工的三路数据：
//  1. agents 账本已持久化的 worker.run.recorded（含全量累计 WorkerPersistedStats）；
//  2. 本进程内存近期已完成但尚未落盘的记录（按 runId 幂等去重）；
//  3. 既有交付单元账本回溯的历史执行事实（按 (agentId, unit, storyId, stage) + 15 秒窗口严格去重，保留 ledger 丢弃重复 backfill）。
func mergeWorkerAgentHistory(
	agentID string,
	av *store.AgentsView,
	recent []domain.WorkerRunRecord,
	backfill []domain.WorkerRunRecord,
	unitNames map[string]string,
) ([]domain.WorkerRunRecord, WorkerStats) {
	var stats WorkerStats
	var ledgerRecords []domain.WorkerRunRecord
	seenRunIDs := map[string]bool{}
	var ledgerKeys []store.WorkerRunKey

	if av != nil {
		if ps, ok := av.WorkerPersistedStats[agentID]; ok {
			stats = WorkerStats{
				TotalRuns:   ps.TotalRuns,
				SuccessRuns: ps.SuccessRuns,
				FailedRuns:  ps.FailedRuns,
				TotalTokens: ps.TotalTokens,
				LastRunAt:   ps.LastRunAt,
			}
		}
		for _, rec := range av.WorkerHistory[agentID] {
			r := fillWorkerUnitName(rec, unitNames)
			if r.Source == "" {
				r.Source = domain.WorkerRunSourceLedger
			}
			ledgerRecords = append(ledgerRecords, r)
		}
		for _, key := range av.WorkerRunIndex[agentID] {
			if key.RunID != "" {
				seenRunIDs[key.RunID] = true
			}
			ledgerKeys = append(ledgerKeys, key)
		}
	}

	// 合并进程内刚完成但异步协程尚未落盘的记录（按 runId 去重，避免短暂窗口闪烁或双计）。
	for _, rec := range recent {
		runID := strings.TrimSpace(rec.RunID)
		if runID != "" && seenRunIDs[runID] {
			continue
		}
		if runID != "" {
			seenRunIDs[runID] = true
		}
		r := fillWorkerUnitName(rec, unitNames)
		if r.Source == "" {
			r.Source = domain.WorkerRunSourceLedger
		}
		ledgerRecords = append(ledgerRecords, r)
		ledgerKeys = append(ledgerKeys, store.WorkerRunKey{
			RunID:      r.RunID,
			Unit:       r.Unit,
			StoryID:    r.StoryID,
			Stage:      r.Stage,
			FinishedAt: r.FinishedAt,
		})
		addWorkerRunToStats(&stats, r)
	}

	merged := make([]domain.WorkerRunRecord, 0, len(ledgerRecords)+len(backfill))
	merged = append(merged, ledgerRecords...)
	for _, bf := range backfill {
		if isBackfillDuplicatedByLedger(bf, ledgerKeys) {
			continue
		}
		r := fillWorkerUnitName(bf, unitNames)
		r.Source = domain.WorkerRunSourceBackfill
		merged = append(merged, r)
		addWorkerRunToStats(&stats, r)
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if cmp := compareWorkerTimestamps(merged[i].FinishedAt, merged[j].FinishedAt); cmp != 0 {
			return cmp > 0
		}
		if merged[i].Source != merged[j].Source {
			return merged[i].Source == domain.WorkerRunSourceLedger
		}
		return merged[i].RunID > merged[j].RunID
	})
	return merged, stats
}

// isBackfillDuplicatedByLedger 判断一条单元回溯记录是否与已存在的 ledger 记录属于同一次执行：
// 同一 (agentId, unit, storyId, 规范化 stage) 且 finishedAt 相差 <= 15 秒时丢弃重复 backfill。
func isBackfillDuplicatedByLedger(bf domain.WorkerRunRecord, ledgerKeys []store.WorkerRunKey) bool {
	bfTime, bfOK := parseWorkerTimestamp(bf.FinishedAt)
	bfUnit := strings.TrimSpace(bf.Unit)
	bfStory := strings.TrimSpace(bf.StoryID)
	bfStage := canonicalWorkerStage(bf.Stage)

	for _, lk := range ledgerKeys {
		if strings.TrimSpace(lk.Unit) != bfUnit {
			continue
		}
		if strings.TrimSpace(lk.StoryID) != bfStory {
			continue
		}
		if canonicalWorkerStage(lk.Stage) != bfStage {
			continue
		}
		lkTime, lkOK := parseWorkerTimestamp(lk.FinishedAt)
		if bfOK && lkOK {
			diff := lkTime.Sub(bfTime)
			if diff < 0 {
				diff = -diff
			}
			if diff <= workerHistoryDedupWindow {
				return true
			}
		} else if strings.TrimSpace(lk.FinishedAt) != "" && strings.TrimSpace(lk.FinishedAt) == strings.TrimSpace(bf.FinishedAt) {
			return true
		}
	}
	return false
}

// canonicalWorkerStage 将实时上报与单元回溯的同义阶段名归一为同一去重键，
// 不改变返回给前端展示的原始 Stage 文案。
func canonicalWorkerStage(stage string) string {
	s := strings.TrimSpace(stage)
	switch s {
	case "Clarify 澄清收敛", "Clarify 澄清核查", "Clarify 澄清确认":
		return "clarify"
	case "SIT 部署", "SIT 发布", "SIT 回滚", "环境部署":
		return "deploy"
	}
	if strings.HasSuffix(s, " 发布") || strings.HasSuffix(s, " 部署") || strings.HasSuffix(s, " 回滚") {
		return "deploy"
	}
	return s
}

func fillWorkerUnitName(rec domain.WorkerRunRecord, unitNames map[string]string) domain.WorkerRunRecord {
	if rec.UnitName == "" && rec.Unit != "" && unitNames != nil {
		if name, ok := unitNames[rec.Unit]; ok && name != "" {
			rec.UnitName = name
		}
	}
	return rec
}

func addWorkerRunToStats(st *WorkerStats, rec domain.WorkerRunRecord) {
	st.TotalRuns++
	if rec.Success {
		st.SuccessRuns++
	} else {
		st.FailedRuns++
	}
	if rec.Tokens > 0 {
		st.TotalTokens += rec.Tokens
	}
	if rec.FinishedAt != "" && (st.LastRunAt == "" || compareWorkerTimestamps(rec.FinishedAt, st.LastRunAt) > 0) {
		st.LastRunAt = rec.FinishedAt
	}
}

func parseWorkerTimestamp(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func compareWorkerTimestamps(a, b string) int {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == b {
		return 0
	}
	ta, okA := parseWorkerTimestamp(a)
	tb, okB := parseWorkerTimestamp(b)
	if okA && okB {
		if ta.Before(tb) {
			return -1
		}
		if ta.After(tb) {
			return 1
		}
		return 0
	}
	return strings.Compare(a, b)
}

func factTimestamp(factAt, payloadAt string) string {
	if s := strings.TrimSpace(factAt); s != "" {
		return s
	}
	return strings.TrimSpace(payloadAt)
}

func deriveStartedAt(finishedAt string, durationMs int64) string {
	if durationMs <= 0 {
		return ""
	}
	t, ok := parseWorkerTimestamp(finishedAt)
	if !ok {
		return ""
	}
	return t.Add(-time.Duration(durationMs) * time.Millisecond).UTC().Format(time.RFC3339)
}

func summarizeWorkerNoteDetail(text, fallback string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	parts := make([]string, 0, 2)
	for _, raw := range lines {
		ln := strings.TrimSpace(raw)
		if ln == "" || strings.HasPrefix(ln, "<!--") || strings.HasPrefix(ln, "```") {
			continue
		}
		ln = strings.TrimSpace(strings.TrimLeft(ln, "#"))
		if ln == "" {
			continue
		}
		parts = append(parts, ln)
		if len(parts) >= 2 {
			break
		}
	}
	if len(parts) == 0 {
		return truncateWorkerDetail(fallback)
	}
	return truncateWorkerDetail(strings.Join(parts, " · "))
}

// getWorkerHistory 处理 GET /api/workers/{id}/history?limit=50&status=all|success|failed，
// 返回单名平台员工聚合去重后的完整历史工作流水与累计统计。
func (s *Server) getWorkerHistory(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	id := strings.TrimSpace(c.ItemID)
	if !domain.IsPlatformWorker(id) {
		return fmt.Errorf("%w：平台员工 %s", errNotFound, id)
	}

	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if status == "" {
		status = "all"
	}
	switch status {
	case "all", "success", "failed":
	default:
		return fmt.Errorf("%w：status 仅支持 all、success 或 failed", errBadRequest)
	}

	limit := defaultWorkerHistoryLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return fmt.Errorf("%w：limit 必须为正整数", errBadRequest)
		}
		limit = n
	}
	if limit > maxWorkerHistoryLimit {
		limit = maxWorkerHistoryLimit
	}

	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	backfill, unitNames := s.loadWorkerBackfill(r.Context(), false)
	recent := s.workerTrackerInit().RecentRuns(id)
	allRecords, stats := mergeWorkerAgentHistory(id, av, recent, backfill[id], unitNames)

	filtered := make([]domain.WorkerRunRecord, 0, len(allRecords))
	for _, rec := range allRecords {
		switch status {
		case "success":
			if !rec.Success {
				continue
			}
		case "failed":
			if rec.Success {
				continue
			}
		}
		filtered = append(filtered, rec)
	}

	total := len(filtered)
	switch status {
	case "all":
		if stats.TotalRuns > total {
			total = stats.TotalRuns
		}
	case "success":
		if stats.SuccessRuns > total {
			total = stats.SuccessRuns
		}
	case "failed":
		if stats.FailedRuns > total {
			total = stats.FailedRuns
		}
	}

	items := filtered
	if len(items) > limit {
		items = items[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"agentId": id,
		"total":   total,
		"items":   items,
		"stats":   stats,
	})
	return nil
}
