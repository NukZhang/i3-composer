package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// Issue 同步（005）：把绑定仓库里的 issue 读成需求池工作项。
//
// 两条硬约束：
//  1. 先读完并解析整页，再逐条落账。读取失败留空，落账失败后可按已落来源和预留编号重试。
//  2. 重复同步同一 issue 且内容未变时，不新建、不多写事实；内容变了才落
//     item.source 更新来源状态，历史不覆盖。

type issueSyncRequest struct {
	Unit string `json:"unit"`
}

type issueSyncItem struct {
	ID       string  `json:"id"`
	Number   string  `json:"number"`
	Title    string  `json:"title"`
	Type     string  `json:"type"`
	TypeFrom string  `json:"typeFrom"`
	State    string  `json:"state"`
	URL      string  `json:"url"`
	Reason   *string `json:"reason,omitempty"`
	Existing bool    `json:"existing,omitempty"`
}

type issueSyncResponse struct {
	Unit      string          `json:"unit"`
	Read      int             `json:"read"`
	Limit     int             `json:"limit"`
	More      bool            `json:"more"`
	Created   int             `json:"created"`
	Updated   int             `json:"updated"`
	Unchanged int             `json:"unchanged"`
	Skipped   int             `json:"skipped"`
	Items     []issueSyncItem `json:"items"`
	CheckedAt string          `json:"checkedAt"`
}

// syncProjectIssues 是 POST /api/projects/{id}/issues/sync。
func (s *Server) syncProjectIssues(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	var in issueSyncRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Unit = strings.TrimSpace(in.Unit)
	if in.Unit == "" {
		return fmt.Errorf("%w：请先选择要把 issue 落到哪个交付单元", errBadRequest)
	}
	proj := r.PathValue("id")
	binding, err := s.projectRepoBinding(r.Context(), proj)
	if err != nil {
		return err
	}
	if binding == nil {
		return fmt.Errorf("%w：项目还没有绑定仓库", errBadRequest)
	}
	if binding.Provider == gitcred.GiteeProvider {
		return fmt.Errorf("%w：Gitee 需求同步未接入", errBadRequest)
	}
	// 单元必须属于本项目且未作废：issue 落到别人项目的单元上，需求池会串。
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	found := false
	for _, u := range uv.Units {
		if u.ID == in.Unit && u.Proj == proj {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("%w：单元 %s 不属于项目 %s 或已作废", errBadRequest, in.Unit, proj)
	}
	_, baseURL, token, err := s.credentialFor(r.Context(), binding.CredentialID)
	if err != nil {
		return err
	}
	list, err := scm.Issues(r.Context(), scmHTTPClient, scm.Ref{
		Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token,
	}, 1)
	if err != nil {
		// 读失败是 502：仓库原文照搬，让人能判断是凭据、权限还是网络。
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}

	resp := issueSyncResponse{Unit: in.Unit, Read: len(list.Issues), Limit: scm.IssuePageLimit,
		More: list.More, Items: make([]issueSyncItem, 0, len(list.Issues)), CheckedAt: nowStamp()}
	floor := sync.OnceValues(func() (int, error) { return s.historicalItemNumber(r.Context(), in.Unit, uv) })
	// 旧 OpID 没有仓库维度。同号同 revision 的新仓库不能复用旧事实；仓库路径中的斜杠要留在同一段内。
	opPrefix := "issues/sync-source/" + url.PathEscape(in.Unit) + "/" + url.PathEscape(binding.Provider) + "/" + url.PathEscape(binding.Repo)
	stamp := nowStamp()
	for _, issue := range list.Issues {
		// 类型判据在 scm 层（T025）：标签优先、GitLab incident 次之、缺省功能并标出来源。
		// 两处各判一套，页面与账本迟早给出不同的类型。
		typ, from := scm.IssueType(issue)
		reason := ""
		if strings.TrimSpace(issue.Body) == "" {
			reason = "正文缺失"
		}
		item := issueSyncItem{Number: issue.Number, Title: issue.Title,
			Type: typ, TypeFrom: from, State: issue.State, URL: issue.URL, Reason: &reason}
		src := &store.ItemSource{
			Kind: "issue", Provider: binding.Provider, Repo: binding.Repo,
			Number: issue.Number, Title: issue.Title, URL: issue.URL,
			Revision: issue.Revision, State: issue.State, Type: typ, TypeFrom: from,
			Assignees: issue.Assignees, ReadAt: stamp, Reason: &reason,
		}
		op := itemNumberOperation{id: opPrefix + "/" + url.PathEscape(issue.Number), actor: c.Role.String()}
		id, change, err := s.syncIssue(r.Context(), in.Unit, op, src, floor)
		if err != nil {
			return err
		}
		item.ID, item.Existing = id, change != store.FactItemCreated
		switch change {
		case store.FactItemCreated:
			resp.Created++
		case store.FactItemSource:
			resp.Updated++
		default:
			resp.Unchanged++
		}
		resp.Items = append(resp.Items, item)
	}
	// 缺陷写回的 issue 也在这里更新状态（Gitee #IL2RJ4）：
	// 关掉 issue 只让「来源已关闭」这个标签变化，缺陷本身、交付历史与 tag 事实一条不改。
	s.mirrorDefectIssueStates(r.Context(), in.Unit, *binding, list.Issues, c.Role.String())
	s.publish(in.Unit, store.FactItemSource, map[string]any{"unit": in.Unit,
		"created": resp.Created, "updated": resp.Updated})
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// mirrorDefectIssueStates 把本轮读到的 issue 状态并回对应缺陷的引用。
//
// 只落一条新的 defect.issue 引用事实：缺陷事实不可变，重放时后到的引用覆盖状态字段。
// 状态没变就不落，保持「同一 revision 不重复写」的口径。
func (s *Server) mirrorDefectIssueStates(ctx context.Context, unit string, binding store.RepoBinding, issues []scm.Issue, actor string) (int, error) {
	count := 0
	if len(issues) == 0 {
		return 0, nil
	}
	facts, err := s.Log.Load(ctx, unit)
	if err != nil {
		return count, err
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		return count, err
	}
	byNumber := make(map[string]scm.Issue, len(issues))
	for _, issue := range issues {
		byNumber[issue.Number] = issue
	}
	for _, defect := range v.Defects {
		ref := defect.Issue
		if ref == nil || ref.Number == "" || ref.Provider != binding.Provider || ref.Repo != binding.Repo {
			continue
		}
		issue, ok := byNumber[ref.Number]
		if !ok || issue.State == "" || issue.State == ref.State {
			continue
		}
		next := *ref
		next.State = issue.State
		if issue.URL != "" {
			next.URL = issue.URL
		}
		next.By, next.At = actor, nowStamp()
		if _, err := s.Log.AppendOp(ctx, unit, defectIssueOp(defect.ID, next.Provider, next.Repo, next.Number)+
			"/state/"+issue.State+"/"+url.PathEscape(issue.Revision)+"/"+fmt.Sprint(v.Seq), store.FactDefectIssue, actor,
			map[string]any{"defect": defect.ID, "issue": next}); err != nil {
			return count, err
		}
		count++
		s.publish(unit, store.FactDefectIssue, map[string]any{"defect": defect.ID, "state": issue.State})
	}
	return count, nil
}

// displayTitle 把 issue 标题裁到工作项标题上限（沿用 80 字），
// 完整原文留在 Source.Title，页面回查用得到。
func displayTitle(title string) string {
	rs := []rune(strings.TrimSpace(title))
	if len(rs) <= 80 {
		return string(rs)
	}
	return string(rs[:80])
}

// 同一来源的编号预留跨请求和 revision 复用。单元事实的操作键按请求区分，
// CAS 冲突后从投影重判，才能区分本次确实创建与另一实例已导入。
func (s *Server) syncIssue(ctx context.Context, unit string, op itemNumberOperation, src *store.ItemSource, floor func() (int, error)) (string, string, error) {
	attempt := op.id + "/" + url.PathEscape(src.Revision) + "/" + rand.Text()
	for range itemNumberAttempts {
		facts, err := s.Log.Load(ctx, unit)
		if err != nil {
			return "", "", err
		}
		view, err := store.Project(unit, facts)
		if err != nil {
			return "", "", err
		}
		var current *store.Item
		for _, item := range view.Items {
			old := item.Source
			if old != nil && old.Kind == "issue" && old.Provider == src.Provider && old.Repo == src.Repo && old.Number == src.Number &&
				(current == nil || item.ID < current.ID) {
				current = item
			}
		}
		var typ, suffix string
		var payload any
		if current != nil {
			old := current.Source
			// 旧快照缺字段时，同一 revision 的首次实读也要补一次判定。
			sameReason := old.Reason != nil && src.Reason != nil && *old.Reason == *src.Reason
			if old.Revision == src.Revision && old.State == src.State && old.Type == src.Type && old.Title == src.Title && slices.Equal(old.Assignees, src.Assignees) && sameReason {
				return current.ID, "", nil
			}
			// 来源关闭或重开只影响出处，交付历史仍由原来的事实重放。
			typ, suffix = store.FactItemSource, "/source/"+url.PathEscape(src.State)
			payload = map[string]any{"id": current.ID, "source": src}
		} else {
			high, err := floor()
			if err != nil {
				return "", "", err
			}
			// 保留同步的多位编号能力，否则一页 100 条 Issue 无法全部导入。
			id, err := s.reserveItemNumber(ctx, op, high, math.MaxInt)
			if err != nil {
				return "", "", err
			}
			typ, suffix = store.FactItemCreated, "/create"
			payload = store.Item{
				ID: id, Title: displayTitle(src.Title), PT: 2, St: "todo", Owner: "BA", Kind: "Story",
				PBC: unit, Type: src.Type, Mode: "fast", Env: "test", Run: "idea", Source: src,
			}
		}
		fact, err := s.Log.AppendOp(ctx, unit, attempt+suffix, typ, op.actor, payload, store.AppendCondition{AfterSeq: view.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		var saved struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(fact.Payload, &saved); err != nil {
			return "", "", err
		}
		return saved.ID, fact.Type, nil
	}
	return "", "", store.ErrAppendBusy
}

// ---------- Backlog Story 的来源 issue（005 / US4） ----------
//
// 需求从仓库读进来之后，Backlog 里拆出的 Story 有时与某条 issue 是同一件事。
// 页面需要能点回去，但不能为此改生成产物：这里是只读匹配，写进草稿会让历史版本的
// 对照随生成变化漂移，也让「哪一版对应哪条 issue」失去可核对性。
//
// 匹配口径是标题逐字相等：模糊匹配会把「超期冻结」与「超期冻结（二期）」拼成一条，
// 点回去的就不是用户当时说的那条需求。没有同名 issue 时如实是空。

// backlogStoryIssues 为草稿里每条 Story 找同名的来源 issue。
func (s *Server) backlogStoryIssues(r *http.Request, job store.BacklogGeneration, view *backlogViewDraft) map[string]*backlogStoryIssue {
	// 没有绑定仓库或读不到单元账本时，结论只能是「没有出处」——不猜。
	binding, err := s.projectRepoBinding(r.Context(), job.ProjectID)
	if err != nil || binding == nil || view == nil {
		return nil
	}
	scope, err := loadBacklogScopeFor(r.Context(), s.Log, job.ProjectID, job.UnitID)
	if err != nil || (scope.unit.ScopeStartSeq > 0 && scope.sourceBoundary == 0) {
		return nil
	}
	// 跨项目重登会复用单元账本，只有当前归属登记之后的来源才属于本项目。
	start := sort.Search(len(scope.unitFacts), func(i int) bool {
		return scope.unitFacts[i].Seq >= scope.sourceBoundary
	})
	v, err := store.Project(scope.unit.ID, scope.unitFacts[start:])
	if err != nil || len(v.Items) == 0 {
		return nil
	}
	byTitle := map[string]*backlogStoryIssue{}
	for _, it := range v.Items {
		source := it.Source
		if source == nil || source.Kind != "issue" || source.Title == "" ||
			source.Provider != binding.Provider || source.Repo != binding.Repo {
			continue
		}
		if current, seen := byTitle[source.Title]; seen {
			if current == nil {
				continue
			}
			if current.Number != source.Number || current.URL != source.URL {
				// 标题无法区分不同出处；后续同名记录也不能消除歧义。
				byTitle[source.Title] = nil
				continue
			}
			// 同一出处的重复工作项取字典序最小的编号，让摘要不受 map 遍历顺序影响。
			if current.ID <= it.ID {
				continue
			}
		}
		byTitle[source.Title] = &backlogStoryIssue{
			ID: it.ID, Number: source.Number, URL: source.URL,
			State: source.State, Title: source.Title,
		}
	}
	if len(byTitle) == 0 {
		return nil
	}
	out := make(map[string]*backlogStoryIssue, len(view.Stories))
	for _, story := range view.Stories {
		// 没有同名 issue 的 Story 显式给 nil：页面据此说「无出处」，
		// 而不是把「还没查」与「查过没有」混成同一件事。
		out[story.ID] = byTitle[story.Title]
	}
	return out
}
