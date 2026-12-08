package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 ISS-17 的影子作业与对照度量（POST /api/agents/{id}/shadow-runs、
// GET /api/agents/{id}/shadow-comparison）。
//
// 影子作业的定位：同一次任务在新旧两版规则下各跑一份。现行版走既有的 dispatch 与
// 交付链；候选版（新规则）作为「影子」执行，结果只进 @shadow 账本，**不参与任何交付结论**。
// 这不是另起一套执行引擎——影子的任务标识、会话与派发号沿用 domain.DispatchRequest 的
// 同一套字段与校验，只是结论落在独立账本上，读交付结论的代码碰不到它。
//
// 为什么五项指标要复用既有结构而不是新写一套：
//   - 一次通过率与交付耗时就是 deliveryAttemptMetrics 的 Passed/Total 与
//     deliveryDurationMetrics.record；重写一遍会出现两套口径，页面与闸门对不上。
//   - 返工次数进既有的失败桶（deliveryFailureMetrics），与交付指标同一套 stage 说法。
//   - 真正缺的只有两项：Unknown 次数与人工干预次数，在下面单独补。
//
// Unknown 与失败分开：Unknown 是「判不了」（没有回执、证据对不上、执行器没给结论），
// 它既不是通过也不是失败。混进任何一边都会让通过率虚高或返工虚高（宪法 II）。
//
// 人工干预次数来自 Decision 账本（ISS-10）：影子执行用到的会话里，由真人落下的 L2 结论
// 就是一次人工干预。这里不另记「有人介入」的事实——两套真相迟早对不上。

// shadowRunID 是执行标识与任务标识的字符范围：与派发契约同一套（字母数字与 _-）。
var shadowRunID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

// shadowRunInput 是记录一次影子执行的请求体。taskId 是同一任务在新旧两版之间共用的键，
// id 是这一次执行的唯一标识。
type shadowRunInput struct {
	ID         string `json:"id"`
	TaskID     string `json:"taskId"`
	Variant    string `json:"variant"`
	SessionID  string `json:"sessionId"`
	PublishSeq int    `json:"publishSeq"`
	Version    string `json:"version"`
	Digest     string `json:"digest"`
	Outcome    string `json:"outcome"`
	Evidence   string `json:"evidence"`
	Reason     string `json:"reason"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

// shadowRunView 是一次影子执行的展示形状。结论原样给出（含 Unknown），页面不再推一遍。
type shadowRunView struct {
	TaskID    string `json:"taskId"`
	RunID     string `json:"runId"`
	SessionID string `json:"sessionId,omitempty"`
	Status    string `json:"status"`
	At        string `json:"at,omitempty"`
	Seq       int    `json:"seq,omitempty"`
	ElapsedMS *int64 `json:"elapsedMs,omitempty"`
	Href      string `json:"href"`
}

// shadowVariantMetrics 是一个版本的五项指标。
//   - FirstPass（一次通过率）与 Duration（交付耗时）直接复用交付指标的结构；
//   - Rework 用交付失败桶记录（kind=shadow / stage=rework）；
//   - Unknown 与 Interventions 是既有结构里没有的两项，单独补。
type shadowVariantMetrics struct {
	Variant       string                   `json:"variant"`
	FirstPass     deliveryAttemptMetrics   `json:"firstPass"`
	Duration      deliveryDurationMetrics  `json:"duration"`
	Rework        deliveryMetricCount      `json:"rework"`
	Unknown       deliveryMetricCount      `json:"unknown"`
	Interventions deliveryMetricCount      `json:"interventions"`
	Failures      []deliveryFailureMetrics `json:"failures"`
	Runs          []shadowRunView          `json:"runs"`
}

// shadowComparisonView 是新旧两版的并排对照。Verdict 是放量闸与页面共用的同一份判据。
type shadowComparisonView struct {
	AgentID   string               `json:"agentId"`
	At        string               `json:"at"`
	Baseline  shadowVariantMetrics `json:"baseline"`
	Candidate shadowVariantMetrics `json:"candidate"`
	Verdict   domain.ShadowVerdict `json:"verdict"`
}

func (s *Server) registerShadowRoutes(m *http.ServeMux) {
	// 只认带前缀的路径：不写 Method 的组合会和 /api/agents/{id} 抢同一段。
	m.HandleFunc("POST /api/agents/{id}/shadow-runs", s.wrap(s.recordShadowRun))
	m.HandleFunc("GET /api/agents/{id}/shadow-comparison", s.wrap(s.shadowComparison))
}

// recordShadowRun 记录一次影子执行。
//
// 写入前先判「这次结论能不能被读成通过」：声称通过但没有证据的，按 Unknown 落账，
// 而不是记成一次通过（宪法 II）。越权与非法取值都在追加之前拒绝，账本一条不留。
func (s *Server) recordShadowRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActDeploy); err != nil {
		return err
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	var in shadowRunInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.ID, in.TaskID = strings.TrimSpace(in.ID), strings.TrimSpace(in.TaskID)
	if !shadowRunID.MatchString(in.ID) || !shadowRunID.MatchString(in.TaskID) {
		return fmt.Errorf("%w：影子执行与任务标识需为 1 到 128 字节的字母数字标识", errBadRequest)
	}
	if !domain.ValidShadowVariant(in.Variant) {
		return fmt.Errorf("%w：影子版本只能是 %s / %s", errBadRequest,
			domain.ShadowBaseline, domain.ShadowCandidate)
	}
	in.Outcome, in.Reason = domain.NormalizeShadowOutcome(in.Outcome, in.Evidence)
	if !domain.ValidShadowOutcome(in.Outcome) {
		return fmt.Errorf("%w：影子结论只能是 passed / failed / unknown", errBadRequest)
	}
	// 起止时间必须成对：只有一端时耗时不参加平均，也不补零。
	if (in.StartedAt == "") != (in.FinishedAt == "") {
		return fmt.Errorf("%w：影子执行要么给出完整起止时间，要么都不给", errBadRequest)
	}
	run := store.ShadowRun{
		ID: in.ID, AgentID: a.ID, TaskID: in.TaskID, Variant: in.Variant,
		PublishSeq: in.PublishSeq, Version: in.Version, Digest: in.Digest, SessionID: in.SessionID,
		Outcome: in.Outcome, Evidence: in.Evidence, Reason: in.Reason,
		StartedAt: in.StartedAt, FinishedAt: in.FinishedAt,
	}
	fact, err := s.Log.RecordShadowRun(r.Context(), run, c.Role.String())
	switch {
	case errors.Is(err, store.ErrShadowConflict):
		return fmt.Errorf("%w：%v", errAppendBusy, err)
	case errors.Is(err, store.ErrShadowInvalid):
		return fmt.Errorf("%w：%v", errBadRequest, err)
	case err != nil:
		return err
	}
	// 影子账本不推 SSE：它只服务对照读取，工作台订阅的是交付事实流。
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": a.ID, "runId": run.ID, "variant": run.Variant, "outcome": run.Outcome, "seq": fact.Seq,
	})
	return nil
}

// shadowComparison 读两版对照。只读：不追加任何事实（宪法 I）。
func (s *Server) shadowComparison(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	if c.ItemID == "" {
		return fmt.Errorf("%w：需要指定 Agent", errBadRequest)
	}
	view, err := s.buildShadowComparison(r.Context(), c.ItemID)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
	return nil
}

// buildShadowComparison 把影子账本归并成两版五项指标，并给出放量结论。
// 纯读：同样的账本重放出同样的对照。
func (s *Server) buildShadowComparison(ctx context.Context, agentID string) (shadowComparisonView, error) {
	av, err := s.loadAgents(ctx)
	if err != nil {
		return shadowComparisonView{}, err
	}
	if av.Agents[agentID] == nil {
		return shadowComparisonView{}, fmt.Errorf("%w：Agent %s", errNotFound, agentID)
	}
	facts, err := s.Log.Load(ctx, store.ShadowLedger(agentID))
	if err != nil {
		return shadowComparisonView{}, err
	}
	shadow, err := store.ProjectShadow(agentID, facts)
	if err != nil {
		return shadowComparisonView{}, err
	}
	view := shadowComparisonView{
		AgentID: agentID, At: time.Now().UTC().Format(time.RFC3339),
		Baseline:  shadowVariantMetrics{Variant: domain.ShadowBaseline, Runs: []shadowRunView{}},
		Candidate: shadowVariantMetrics{Variant: domain.ShadowCandidate, Runs: []shadowRunView{}},
	}
	byVariant := map[string]*shadowVariantMetrics{
		domain.ShadowBaseline:  &view.Baseline,
		domain.ShadowCandidate: &view.Candidate,
	}
	failures := map[string]map[string]*deliveryFailureMetrics{
		domain.ShadowBaseline:  {},
		domain.ShadowCandidate: {},
	}
	interventions := map[string]map[string]bool{
		domain.ShadowBaseline:  {},
		domain.ShadowCandidate: {},
	}
	// 任务内按落链顺序归并：第一条是首次尝试，后面的都是返工。
	tasks := map[string][]store.ShadowRun{}
	var order []string
	for _, run := range shadow.Runs {
		if _, seen := tasks[run.TaskID]; !seen {
			order = append(order, run.TaskID)
		}
		tasks[run.TaskID] = append(tasks[run.TaskID], run)
	}
	for _, taskID := range order {
		runs := tasks[taskID]
		// 同一任务里每个版本各算各的耗时与首次尝试：新旧两版各跑一份，
		// 版内第一条才是「一次通过」的候选，另一版的那条不是返工。
		first := map[string]store.ShadowRun{}
		last := map[string]store.ShadowRun{}
		attempts := map[string]int{}
		for _, run := range runs {
			metrics := byVariant[run.Variant]
			if metrics == nil {
				continue
			}
			if _, ok := first[run.Variant]; !ok {
				first[run.Variant] = run
			}
			last[run.Variant] = run
			attempts[run.Variant]++
			sample := deliveryMetricSample{
				ProjectID: agentID, RunID: run.ID, Status: run.Outcome, At: run.FinishedAt,
				Seq:  run.Seq,
				Href: "/api/agents/" + url.PathEscape(agentID) + "/shadow-comparison",
			}
			if attempts[run.Variant] == 1 {
				// 一次通过率只看每个任务的第一条结论：返工后的成功不算「一次通过」。
				metrics.FirstPass.add(sample, run.Outcome == domain.ShadowPassed)
			} else {
				metrics.Rework.add(sample)
				recordDeliveryFailure(failures[run.Variant], "shadow", "rework", sample)
			}
			if run.Outcome == domain.ShadowUnknown {
				metrics.Unknown.add(sample)
			}
			if err := s.countShadowInterventions(ctx, run, interventions[run.Variant], metrics); err != nil {
				return shadowComparisonView{}, err
			}
			metrics.Runs = append(metrics.Runs, shadowRunView{
				TaskID: taskID, RunID: run.ID, SessionID: run.SessionID, Status: run.Outcome,
				At: run.FinishedAt, Seq: run.Seq, Href: sample.Href,
			})
		}
		for variant, start := range first {
			metrics := byVariant[variant]
			elapsed := metrics.Duration.record(start.StartedAt, last[variant].FinishedAt)
			if elapsed == nil {
				continue
			}
			// 耗时挂在该版本最后一条样本上：页面点得开，也知道算的是哪一段。
			for i := len(metrics.Runs) - 1; i >= 0; i-- {
				if metrics.Runs[i].RunID == last[variant].ID {
					metrics.Runs[i].ElapsedMS = elapsed
					break
				}
			}
		}
	}
	for variant, bucket := range failures {
		metrics := byVariant[variant]
		metrics.Failures = make([]deliveryFailureMetrics, 0, len(bucket))
		for _, item := range bucket {
			item.Samples = latestDeliverySamples(item.Samples)
			metrics.Failures = append(metrics.Failures, *item)
		}
		sort.Slice(metrics.Failures, func(i, j int) bool {
			return metrics.Failures[i].Stage < metrics.Failures[j].Stage
		})
		metrics.Runs = latestShadowSamples(metrics.Runs)
	}
	view.Verdict = domain.CompareShadow(toShadowMetrics(view.Baseline), toShadowMetrics(view.Candidate))
	return view, nil
}

// countShadowInterventions 从 Decision 账本数人工干预。
//
// 只认 L2 且由真人落下的结论：L0 是自动的、L1 是到期继续，两者都不是「人接手改结果」。
// 同一条决策只算一次（多次执行共用同一条拍板时不能重复计数）。
// 会话标识不是合法的 base32 会话号时直接跳过：不拿一个拼出来的账本名去读。
func (s *Server) countShadowInterventions(ctx context.Context, run store.ShadowRun,
	seen map[string]bool, metrics *shadowVariantMetrics) error {
	if !sessionIDPattern.MatchString(run.SessionID) {
		return nil
	}
	facts, err := s.Log.Load(ctx, store.SessionLedger(run.SessionID))
	if err != nil {
		return err
	}
	view, err := store.ProjectSession(run.SessionID, facts)
	if err != nil {
		return err
	}
	for _, record := range view.Decisions {
		if record.Level != domain.DecisionLevelApprove || record.State != domain.DecisionResolved ||
			record.Auto || !domain.HumanDecisionActor(record.By) || seen[record.ID] {
			continue
		}
		seen[record.ID] = true
		metrics.Interventions.add(deliveryMetricSample{
			ProjectID: run.AgentID, RunID: run.ID, Status: record.Resolution,
			At: record.ResolvedAt, Seq: record.Seq,
			Href: "/api/dispatches/" + url.PathEscape(record.DispatchID) + "/decisions",
		})
	}
	return nil
}

// toShadowMetrics 把视图收敛成领域判据要的五项数。耗时取交付耗时桶的平均值。
func toShadowMetrics(metrics shadowVariantMetrics) domain.ShadowMetrics {
	out := domain.ShadowMetrics{
		FirstPassPassed: metrics.FirstPass.Passed,
		FirstPassTotal:  metrics.FirstPass.Total,
		Rework:          metrics.Rework.Count,
		Unknown:         metrics.Unknown.Count,
		Interventions:   metrics.Interventions.Count,
		DurationCount:   metrics.Duration.Count,
	}
	if metrics.Duration.AverageMS != nil {
		out.DurationAverageMS = *metrics.Duration.AverageMS
	}
	return out
}

func latestShadowSamples(samples []shadowRunView) []shadowRunView {
	const sampleLimit = 30
	if len(samples) == 0 {
		return []shadowRunView{}
	}
	sort.SliceStable(samples, func(i, j int) bool {
		if samples[i].At != samples[j].At {
			return samples[i].At > samples[j].At
		}
		return samples[i].Seq > samples[j].Seq
	})
	return samples[:min(len(samples), sampleLimit)]
}

// shadowRolloutGate 是放量前的闸门判据：候选版相对现行版没有改善，就不放量。
//
// 为什么首发 10%（Rollout == 0 → 10）不在这里拦：首发是灰度的起点，此时还没有任何
// 影子样本可对照，要求「有改善」等于永远放不出第一档。放量（10 → 50 → 100）才是
// 这条 issue 说的「放量」：已有影子样本可对照，没有改善就不许扩。
//
// 没有数据时 CompareShadow 返回 Unknown，同样拒绝——宪法 II：判不了不是可以放。
func (s *Server) shadowRolloutGate(ctx context.Context, agentID string, next int) error {
	if next <= 10 {
		return nil
	}
	view, err := s.buildShadowComparison(ctx, agentID)
	if err != nil {
		return err
	}
	if view.Verdict.Verdict == domain.ShadowImproved {
		return nil
	}
	reasons := strings.Join(view.Verdict.Reasons, "；")
	if reasons == "" {
		reasons = "候选版五项指标没有可核对的改善"
	}
	return fmt.Errorf("%w：%s 放量到 %d%% 被拒：%s", errBadRequest, agentID, next, reasons)
}
