package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// Issue 同步（005）：把绑定仓库里的 issue 读成需求池工作项。
//
// 两条硬约束：
//  1. 先读完、全部解析成功，再逐条落账——中途失败不产生半截工作项（FR-009 的同一要求）。
//  2. 重复同步同一 issue 且内容未变时，不新建、不多写事实；内容变了才落
//     item.source 更新来源状态，历史不覆盖。

type issueSyncRequest struct {
	Unit string `json:"unit"`
}

type issueSyncItem struct {
	ID       string `json:"id"`
	Number   string `json:"number"`
	Title    string `json:"title"`
	Type     string `json:"type"`
	TypeFrom string `json:"typeFrom"`
	State    string `json:"state"`
	URL      string `json:"url"`
	Existing bool   `json:"existing,omitempty"`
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
	if err := Require(c.Role, ActBacklog); err != nil {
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
	v, err := s.load(r, in.Unit)
	if err != nil {
		return err
	}
	existing := map[string]*store.Item{}
	for _, it := range v.Items {
		if it.Source != nil && it.Source.Kind == "issue" && it.Source.Number != "" {
			existing[it.Source.Number] = it
		}
	}

	stamp := nowStamp()
	for _, issue := range list.Issues {
		// 类型判据在 scm 层（T025）：标签优先、GitLab incident 次之、缺省功能并标出来源。
		// 两处各判一套，页面与账本迟早给出不同的类型。
		typ, from := scm.IssueType(issue)
		item := issueSyncItem{Number: issue.Number, Title: issue.Title,
			Type: typ, TypeFrom: from, State: issue.State, URL: issue.URL}
		src := &store.ItemSource{
			Kind: "issue", Provider: binding.Provider, Repo: binding.Repo,
			Number: issue.Number, Title: issue.Title, URL: issue.URL,
			Revision: issue.Revision, State: issue.State, Type: typ, TypeFrom: from, ReadAt: stamp,
		}
		if cur := existing[issue.Number]; cur != nil {
			item.ID, item.Existing = cur.ID, true
			if cur.Source != nil && cur.Source.Revision == issue.Revision && cur.Source.State == issue.State &&
				cur.Source.Type == typ && cur.Source.Title == issue.Title {
				// 同 revision、同状态、同标题：内容没变，不写任何事实。
				resp.Unchanged++
				resp.Items = append(resp.Items, item)
				continue
			}
			// 变化只覆盖来源字段：交付历史（run/tag/version）不动（FR-009）。
			if _, err := s.Log.AppendOp(r.Context(), in.Unit,
				"issues/sync/"+in.Unit+"/"+issue.Number+"/"+revisionKey(issue.Revision, issue.State),
				store.FactItemSource, c.Role.String(), map[string]any{"id": cur.ID, "source": src}); err != nil {
				return err
			}
			resp.Updated++
			resp.Items = append(resp.Items, item)
			continue
		}
		// 新条目：建工作项时直接带上 source，一次落账。
		id, err := s.newIssueItemID(r.Context(), in.Unit)
		if err != nil {
			return err
		}
		item.ID = id
		payload := map[string]any{
			"id": id, "t": displayTitle(issue.Title), "pt": 2, "st": "todo",
			"owner": "BA", "kind": "Story", "pbc": in.Unit, "type": typ, "mode": "fast",
			"env": "test", "run": "idea", "source": src,
		}
		if _, err := s.Log.AppendOp(r.Context(), in.Unit,
			"issues/sync/"+in.Unit+"/"+issue.Number+"/"+issue.Revision,
			store.FactItemCreated, c.Role.String(), payload); err != nil {
			return err
		}
		resp.Created++
		resp.Items = append(resp.Items, item)
	}
	s.publish(in.Unit, store.FactItemSource, map[string]any{"unit": in.Unit,
		"created": resp.Created, "updated": resp.Updated})
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// revisionKey 是「变化事实」的 OpID 段：同一次读取中同一 revision 只落一条。
//
// 带上状态的原因：同 revision 但状态变了（关闭→重开）也是一次真变化；
// 只用 revision 去重会把「重开」当成「没变」。
func revisionKey(revision, state string) string {
	r := strings.TrimSpace(revision)
	if r == "" {
		r = "unknown"
	}
	return r + "/" + strings.TrimSpace(state)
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

// newIssueItemID 生成工作项编号：US-xx，按当前账本已有的最大编号往后排。
//
// 为什么不复用 issue 编号：需求池的编号是 i3 内的稳定标识，页面与账本都按它引用；
// issue 编号住在来源里（Source.Number），两者各司其职。
func (s *Server) newIssueItemID(ctx context.Context, unit string) (string, error) {
	facts, err := s.Log.Load(ctx, unit)
	if err != nil {
		return "", err
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		return "", err
	}
	max := 0
	for id := range v.Items {
		var n int
		if _, err := fmt.Sscanf(id, "US-%d", &n); err == nil && n > max {
			max = n
		}
	}
	return fmt.Sprintf("US-%02d", max+1), nil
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
	facts, err := s.Log.Load(r.Context(), job.UnitID)
	if err != nil {
		return nil
	}
	v, err := store.Project(job.UnitID, facts)
	if err != nil || len(v.Items) == 0 {
		return nil
	}
	byTitle := map[string]*backlogStoryIssue{}
	for _, it := range v.Items {
		if it.Source == nil || it.Source.Kind != "issue" || it.Source.Title == "" {
			continue
		}
		byTitle[it.Source.Title] = &backlogStoryIssue{
			ID: it.ID, Number: it.Source.Number, URL: it.Source.URL,
			State: it.Source.State, Title: it.Source.Title,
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
