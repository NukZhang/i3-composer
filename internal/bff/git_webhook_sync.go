package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

type webhookDispatchResult struct {
	Status        string   `json:"status"`
	MatchedUnits  []string `json:"matchedUnits,omitempty"`
	FactsAppended int      `json:"factsAppended"`
	DurationMs    int64    `json:"durationMs"`
	Detail        string   `json:"detail,omitempty"`
	run           func()
}

type webhookDeliveryRow struct {
	webhookDispatchResult
	Seq          int    `json:"seq"`
	HookID       string `json:"hookId"`
	Provider     string `json:"provider"`
	DeliveryID   string `json:"deliveryId"`
	Kind         string `json:"kind"`
	Repo         string `json:"repo"`
	Branch       string `json:"branch,omitempty"`
	HeadSHA      string `json:"headSha,omitempty"`
	ReviewNumber string `json:"reviewNumber,omitempty"`
	IssueNumber  string `json:"issueNumber,omitempty"`
	At           string `json:"at"`
}

type webhookTarget struct {
	project, unit string
	binding       *effectiveUnitRepo
	independent   bool
}

func matchesWebhook(b *store.RepoBinding, ev scm.WebhookEvent) bool {
	return b != nil && b.Provider == ev.Provider && webhookRepo(b.Repo) == webhookRepo(ev.Repo)
}

// 同一项目仓只读一次基线，独立仓即使路径相同也分别保留单元证据。
func (s *Server) resolveUnitsByRepo(ctx context.Context, cfg store.GitWebhookConfig, ev scm.WebhookEvent) (map[string][]webhookTarget, error) {
	out := map[string][]webhookTarget{}
	if cfg.ProjectID != "" {
		out[cfg.ProjectID] = nil
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return out, err
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return out, err
	}
	for _, p := range pv.Projects {
		if p.Archived || cfg.ProjectID != "" && cfg.ProjectID != p.ID {
			continue
		}
		if ws, ok := pv.WorkspaceByID(p.Ws); ok && ws.Archived {
			continue
		}
		var units []webhookTarget
		inherited := cfg.UnitID == ""
		for _, u := range uv.Units {
			if u.Proj != p.ID || cfg.UnitID != "" && cfg.UnitID != u.ID {
				continue
			}
			if cfg.UnitID != "" {
				out[p.ID] = nil
			}
			if !matchesWebhook(u.SourceRepo(p.Repo), ev) {
				continue
			}
			b, err := s.resolveEffectiveUnitRepo(ctx, u.ID)
			if err != nil {
				return out, err
			}
			if b == nil || !matchesWebhook(b.RepoBinding, ev) {
				continue
			}
			own := u.SourceRepo(nil) != nil
			inherited = inherited || !own
			units = append(units, webhookTarget{p.ID, u.ID, b, own})
		}
		if inherited && matchesWebhook(p.Repo, ev) {
			out[p.ID] = append(out[p.ID], webhookTarget{project: p.ID, binding: &effectiveUnitRepo{RepoBinding: p.Repo}})
		}
		if len(units) > 0 {
			out[p.ID] = append(out[p.ID], units...)
		}
	}
	return out, nil
}

// 验签入口的并发槽随任务移交，ACK 后仍限制在途 SCM 请求数。
func (s *Server) dispatchGitWebhookEvent(ctx context.Context, cfg store.GitWebhookConfig, ev scm.WebhookEvent) webhookDispatchResult {
	run := func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		start := time.Now()
		groups, err := s.resolveUnitsByRepo(ctx, cfg, ev)
		for project, targets := range groups {
			result := webhookDispatchResult{Status: "ignored"}
			if err != nil {
				result.Status, result.Detail = "failed", "binding lookup failed"
			} else {
				result = s.syncWebhookTargets(ctx, cfg, ev, targets)
			}
			result.DurationMs = time.Since(start).Milliseconds()
			row := webhookDeliveryRow{
				webhookDispatchResult: result, HookID: cfg.ID, Provider: ev.Provider, DeliveryID: ev.DeliveryID,
				Kind: ev.Kind, Repo: ev.Repo, Branch: ev.Branch, HeadSHA: ev.HeadSHA,
				ReviewNumber: ev.ReviewNumber, IssueNumber: ev.IssueNumber,
			}
			if row.HeadSHA == "" {
				row.HeadSHA = ev.HeadCommitSHA
			}
			// 即便 SCM 超时也保留失败摘要。平台的原始错误可能含凭据，不入账。
			audit, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			_, e := s.Log.AppendOp(audit, "webhooks:project:"+project, cfg.ID+"/"+ev.DeliveryID, store.FactWebhookSynced, "git-webhook:"+ev.Provider, row)
			stop()
			if e != nil {
				slog.Warn("Webhook 刷新审计写入失败", "hookId", cfg.ID)
			}
		}
	}
	return webhookDispatchResult{Status: "accepted", run: run}
}

func (s *Server) syncWebhookTargets(ctx context.Context, cfg store.GitWebhookConfig, ev scm.WebhookEvent, targets []webhookTarget) webhookDispatchResult {
	result := webhookDispatchResult{Status: "ignored"}
	for _, t := range targets {
		if t.unit != "" {
			result.MatchedUnits = append(result.MatchedUnits, t.unit)
		}
		var n int
		var err error
		var detail string
		switch ev.Kind {
		case scm.WebhookKindPush:
			if t.unit != "" && !t.independent {
				continue
			}
			n, detail, err = s.syncWebhookPushBaseline(ctx, t, ev)
		case scm.WebhookKindReview:
			if t.unit == "" {
				continue
			}
			var advanced bool
			n, advanced, err = s.syncWebhookReview(ctx, t, ev)
			if advanced && result.Status != "failed" {
				result.Status, result.Detail = "synced", ""
			}
		case scm.WebhookKindIssue:
			if t.unit == "" || ev.Provider == gitcred.GiteeProvider {
				continue
			}
			n, err = s.syncWebhookIssue(ctx, t, ev, cfg.AutoCreateItems && (cfg.UnitID != "" || t.independent))
		}
		result.FactsAppended += n
		if err != nil {
			result.Status, result.Detail = "failed", ev.Kind+" refresh failed"
			if ctx.Err() != nil {
				result.Detail = "refresh timeout"
			}
		} else if result.Status != "failed" && n > 0 {
			result.Status, result.Detail = "synced", ""
		} else if result.Status == "ignored" && detail != "" {
			result.Detail = detail
		}
	}
	return result
}

func (s *Server) syncWebhookReview(ctx context.Context, t webhookTarget, ev scm.WebhookEvent) (int, bool, error) {
	facts, err := s.Log.Load(ctx, t.unit)
	if err != nil {
		return 0, false, err
	}
	reviews, err := store.ProjectReviews(t.unit, facts)
	if err != nil {
		return 0, false, err
	}
	var cur, unbound *store.ReviewRef
	for i := range reviews.Refs {
		r := &reviews.Refs[i]
		if r.Number != ev.ReviewNumber {
			continue
		}
		if r.Provider == "" && r.Repo == "" {
			unbound = r
			continue
		}
		if r.Provider == ev.Provider && webhookRepo(r.Repo) == webhookRepo(ev.Repo) {
			cur = r
		}
	}
	number, err := strconv.Atoi(ev.ReviewNumber)
	if err != nil || number <= 0 {
		return 0, false, errBadRequest
	}
	s.storyDAGMu.Lock()
	queue := s.mergeQueue
	s.storyDAGMu.Unlock()
	queued := false
	if queue != nil {
		for _, e := range queue.ListEntries(t.unit) {
			if e.PRNumber == number {
				queued = true
				break
			}
		}
	}
	commit, branch := strings.CutPrefix(ev.HeadBranch, deliveryBranch(t.unit, ""))
	branch = branch && commit != "" && !strings.Contains(commit, "/")
	if cur == nil && !branch && !queued {
		return 0, false, nil
	}
	var rv scm.Review
	if ev.Provider == gitcred.GiteeProvider {
		if cur == nil {
			return 0, false, nil
		}
		v, err := store.Project(t.unit, facts)
		if err != nil {
			return 0, false, err
		}
		checked, err := s.verifiedGiteeReview(ctx, t.unit, v, cur)
		if err != nil {
			return 0, false, err
		}
		rv = *checked
	} else {
		ref, err := s.unitRepoRef(ctx, t.binding)
		if err != nil {
			return 0, false, err
		}
		rv, err = scm.GetReview(ctx, scmHTTPClient, scm.ReviewRef{Ref: ref, Number: ev.ReviewNumber})
		if err != nil {
			return 0, false, err
		}
	}
	if rv.Number != ev.ReviewNumber || !rv.MergeKnown || rv.State == "unknown" {
		return 0, false, store.ErrSnapshotChanged
	}
	if cur != nil && ((cur.Head != "" && rv.Head != "" && cur.Head != rv.Head) || (cur.Base != "" && rv.Base != "" && cur.Base != rv.Base)) {
		return 0, false, store.ErrSnapshotChanged
	}
	if cur == nil && branch && rv.Head == ev.HeadBranch {
		// 交付分支可能先于 opened 事实到达。只更新已由平台核实的读回结论。
		cur = unbound
		if cur == nil {
			cur = &store.ReviewRef{Number: rv.Number}
		}
	}
	n := 0
	if cur != nil {
		stamp, err := s.applyReviewRead(ctx, t.unit, "git-webhook:"+ev.Provider, rv, cur, map[string]any{"source": "webhook", "deliveryId": ev.DeliveryID}, facts)
		if err != nil {
			return 0, false, err
		}
		if stamp != "" {
			n++
		}
	}
	advanced := queued && rv.Merged && queue.markExternallyMerged(ctx, t.unit, number, rv.MergeCommitSHA)
	return n, advanced, nil
}

func (s *Server) syncWebhookPushBaseline(ctx context.Context, t webhookTarget, ev scm.WebhookEvent) (int, string, error) {
	b := t.binding
	if ev.Branch == "" || b.Branch != "" && ev.Branch != b.Branch {
		return 0, "non-tracked branch", nil
	}
	stream, typ, key, projectBaselines := projectsLog, store.FactRepoBaseline, t.project, store.RepoBaselines
	if t.independent {
		stream, typ, key, projectBaselines = t.unit, store.FactUnitRepoBaseline, t.unit, store.UnitRepoBaselines
	}
	facts, err := s.Log.Load(ctx, stream)
	if err != nil {
		return 0, "", err
	}
	bases, err := projectBaselines(facts)
	if err != nil {
		return 0, "", err
	}
	same := func(sha string) bool {
		old := bases[key]
		return old != nil && old.Provider == b.Provider && old.Repo == b.Repo && old.Branch == ev.Branch && sha != "" && old.Head == sha
	}
	if same(ev.HeadSHA) {
		return 0, "unchanged", nil
	}
	var source repoBaselineSource
	if b.managed {
		source.ref, err = s.unitRepoRef(ctx, b)
		if err == nil {
			source.branch, source.head, err = scm.RepositoryBranchHead(ctx, scmHTTPClient, source.ref, b.Branch)
		}
	} else {
		source, err = s.loadRepoBaselineSource(ctx, *b.RepoBinding)
	}
	if err != nil {
		return 0, "", err
	}
	if source.branch != ev.Branch {
		return 0, "non-tracked branch", nil
	}
	if same(source.head.Commit) {
		return 0, "unchanged", nil
	}
	actor := "git-webhook:" + ev.Provider
	source.staticOnly = true
	base, err := s.readBaseline(ctx, t.project, source, actor)
	if err != nil {
		return 0, "", err
	}
	base.Unit = t.unit
	op := transitionOp(facts, "webhook/baseline/"+b.Repo+"/"+source.branch+"/"+base.Head)
	f, err := s.Log.AppendOp(ctx, stream, op, typ, actor, base, store.AppendCondition{AfterSeq: len(facts)})
	if err != nil || f.Seq <= len(facts) {
		return 0, "", err
	}
	s.publish(stream, typ, map[string]any{"id": key})
	return 1, "", nil
}

func (s *Server) syncWebhookIssue(ctx context.Context, t webhookTarget, ev scm.WebhookEvent, create bool) (int, error) {
	facts, err := s.Log.Load(ctx, t.unit)
	if err != nil {
		return 0, err
	}
	v, err := store.Project(t.unit, facts)
	if err != nil {
		return 0, err
	}
	b := t.binding
	linked, defect := false, false
	for _, item := range v.Items {
		src := item.Source
		if src != nil && src.Kind == "issue" && src.Provider == b.Provider && src.Repo == b.Repo && src.Number == ev.IssueNumber {
			linked = true
			break
		}
	}
	for _, d := range v.Defects {
		r := d.Issue
		if r != nil && r.Provider == b.Provider && r.Repo == b.Repo && r.Number == ev.IssueNumber {
			defect = true
			break
		}
	}
	if !linked && !defect && !create {
		return 0, nil
	}
	ref, err := s.unitRepoRef(ctx, b)
	if err != nil {
		return 0, err
	}
	issue, err := scm.GetIssue(ctx, scmHTTPClient, scm.IssueRef{Ref: ref, Number: ev.IssueNumber})
	if err != nil {
		return 0, err
	}
	if issue.Number != ev.IssueNumber || (issue.State != "open" && issue.State != "closed" && issue.State != "rejected") {
		return 0, store.ErrSnapshotChanged
	}
	actor := "git-webhook:" + ev.Provider
	n := 0
	if linked || create && issue.State == "open" {
		typ, from := scm.IssueType(issue)
		reason := ""
		if strings.TrimSpace(issue.Body) == "" {
			reason = "正文缺失"
		}
		src := &store.ItemSource{
			Kind: "issue", Provider: b.Provider, Repo: b.Repo, Number: issue.Number,
			Title: issue.Title, URL: issue.URL, Revision: issue.Revision, State: issue.State,
			Type: typ, TypeFrom: from, Assignees: issue.Assignees, ReadAt: nowStamp(), Reason: &reason,
		}
		op := itemNumberOperation{id: fmt.Sprintf("issues/sync-source/%s/%s/%s/%s", url.PathEscape(t.unit), b.Provider, url.PathEscape(b.Repo), url.PathEscape(issue.Number)), actor: actor}
		_, change, err := s.syncIssue(ctx, t.unit, op, src, func() (int, error) {
			if !create {
				return 0, store.ErrSnapshotChanged
			}
			uv, err := s.loadUnits(ctx)
			if err != nil {
				return 0, err
			}
			return s.historicalItemNumber(ctx, t.unit, uv)
		})
		if err != nil {
			return 0, err
		}
		if change != "" {
			n++
			s.publish(t.unit, change, map[string]any{"unit": t.unit})
		}
	}
	if !defect {
		return n, nil
	}
	count, err := s.mirrorDefectIssueStates(ctx, t.unit, *b.RepoBinding, []scm.Issue{issue}, actor)
	return n + count, err
}

func (s *Server) webhookDeliveries(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	ctx, id := r.Context(), r.PathValue("id")
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	if _, ok := pv.ProjectByID(id); !ok {
		return errNotFound
	}
	if err := checkProjectAccess(pv, id, c, false); err != nil {
		return err
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return errBadRequest
		}
		limit = min(n, 50)
	}
	facts, err := s.Log.Load(ctx, "webhooks:project:"+id)
	if err != nil {
		return err
	}
	rows := make([]webhookDeliveryRow, 0, limit)
	for i := len(facts) - 1; i >= 0 && len(rows) < limit; i-- {
		f := facts[i]
		if f.Type != store.FactWebhookSynced {
			continue
		}
		var row webhookDeliveryRow
		if err := json.Unmarshal(f.Payload, &row); err != nil {
			return err
		}
		row.Seq, row.At = f.Seq, f.At
		rows = append(rows, row)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"deliveries": rows})
	return nil
}
