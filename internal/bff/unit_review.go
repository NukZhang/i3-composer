package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 交付评审（005）：一次交付（打 tag）推成一个 PR/MR，评审在 Git 上完成。
//
// 三条事实分开记的前因后果见 store/facts.go 的 FactReview* 注释。
// 这里负责三件事：生成描述（让人在仓库里看得懂）、调平台、落账。
//
// 「tag 不能被后续失败抹掉」是硬约束：tag 是已经发生的事实，
// 开评审失败只另落一条 failed，页面同时显示「已打 tag / 评审未开成」。

type reviewResponse struct {
	Unit         string      `json:"unit"`
	Tag          string      `json:"tag,omitempty"`
	Commit       string      `json:"commit,omitempty"`
	Review       *reviewView `json:"review"`
	CheckedAt    string      `json:"checkedAt,omitempty"`
	CheckedError string      `json:"checkedError,omitempty"`
}

type reviewView struct {
	Number   string `json:"number,omitempty"`
	URL      string `json:"url,omitempty"`
	State    string `json:"state,omitempty"`
	Merged   bool   `json:"merged"`
	Head     string `json:"head,omitempty"`
	Base     string `json:"base,omitempty"`
	Provider string `json:"provider,omitempty"`
	Repo     string `json:"repo,omitempty"`
	OpenedAt string `json:"openedAt,omitempty"`
	ReadAt   string `json:"readAt,omitempty"`
	Failed   string `json:"failed,omitempty"`
	FailedAt string `json:"failedAt,omitempty"`
}

// unitReview 读回评审结论：账本 + 现场状态（GET）。
func (s *Server) unitReview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	recs, err := s.loadReviews(r.Context(), id)
	if err != nil {
		return err
	}
	resp := reviewResponse{Unit: id}
	cur := recs.CurrentReview()
	if cur != nil {
		resp.Review = &reviewView{
			Number: cur.Number, URL: cur.URL, State: cur.State, Merged: cur.Merged,
			Head: cur.Head, Base: cur.Base, Provider: cur.Provider, Repo: cur.Repo,
			OpenedAt: cur.OpenedAt, ReadAt: cur.ReadAt, Failed: cur.Failed, FailedAt: cur.FailedAt,
		}
	}
	if resp.Review == nil || resp.Review.Number == "" || resp.Review.Provider == "" {
		// 没有评审、或只有「想开但没开成」：如实返回，不去平台现查。
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	// 现场读平台。读失败时保留账本里的最后结论，并带 checkedError——
	// 不把「读不到」写成「状态变了」。
	binding, err := s.projectRepoForUnit(r.Context(), id)
	if err != nil || binding == nil {
		resp.CheckedAt, resp.CheckedError = nowStamp(), "项目还没有绑定仓库"
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	_, baseURL, token, err := s.credentialFor(r.Context(), binding.CredentialID)
	if err != nil {
		resp.CheckedAt, resp.CheckedError = nowStamp(), err.Error()
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	rv, err := scm.GetReview(r.Context(), scmHTTPClient, scm.ReviewRef{
		Ref:    scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token},
		Number: resp.Review.Number,
	})
	resp.CheckedAt = nowStamp()
	if err != nil {
		resp.CheckedError = err.Error()
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	// 状态变化才落新事实：读回本身也是「读到过什么」，但不该每次刷新都写一条。
	// OpID 带状态：同一状态重复读只去重一次，状态再变才是一条新事实。
	if rv.State != resp.Review.State || rv.Merged != resp.Review.Merged {
		payload := map[string]any{
			"unit": id, "number": rv.Number, "state": rv.State, "merged": rv.Merged,
			"at": nowStamp(),
		}
		if _, err := s.Log.AppendOp(r.Context(), id, "review/read/"+rv.Number+"/"+rv.State,
			store.FactReviewRead, c.Role.String(), payload); err != nil {
			return err
		}
		resp.Review.State, resp.Review.Merged, resp.Review.ReadAt = rv.State, rv.Merged, nowStamp()
		s.publish(id, store.FactReviewRead, map[string]any{"unit": id, "state": rv.State})
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// openUnitReview 手动发起评审（POST）。
//
// 打 tag 后的自动路径（T040）也调同一个 openReviewForUnit，
// 这样手动与自动只有一条实现，不会出现「自动开出来的评审和手动的不一样」。
func (s *Server) openUnitReview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActTag); err != nil {
		return err
	}
	var in struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	id := r.PathValue("id")
	rv, err := s.openReviewForUnit(r, c, id, strings.TrimSpace(in.Tag))
	if err != nil {
		// 输入类拒绝（没 tag、单元不是 PBC、未开自动评审）是 400，由 wrap 映射；
		// 只有平台调用失败才是 502——两者给人的动作完全不同：一个改输入，一个去仓库里看原文。
		if errors.Is(err, errBadRequest) || errors.Is(err, errNotFound) {
			return err
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusCreated, reviewResponse{Unit: id, Tag: in.Tag, Review: rv})
	return nil
}

// openReviewForUnit 是发起的唯一路径。返回的 *reviewView 不含账本状态，只含平台结论。
func (s *Server) openReviewForUnit(r *http.Request, c reqCtx, id, tag string) (*reviewView, error) {
	ctx := r.Context()
	if tag == "" {
		return nil, fmt.Errorf("%w：请指定已打好的 tag", errBadRequest)
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return nil, err
	}
	var unit *store.Unit
	for i := range uv.Units {
		if uv.Units[i].ID == id {
			unit = &uv.Units[i]
		}
	}
	if unit == nil {
		return nil, fmt.Errorf("%w：单元 %s 不存在", errNotFound, id)
	}
	if domain.ParseKind(unit.Kind) != domain.KindPBC {
		return nil, fmt.Errorf("%w：Agent 单元没有代码评审", errBadRequest)
	}
	v, err := s.load(r, id)
	if err != nil {
		return nil, err
	}
	if len(v.Commits) == 0 || v.Commits[0].Tag != tag {
		return nil, fmt.Errorf("%w：tag %s 不在当前 HEAD 上，先打 tag 再提评审", errBadRequest, tag)
	}
	binding, err := s.projectRepoForUnit(ctx, id)
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, fmt.Errorf("%w：项目还没有绑定仓库", errBadRequest)
	}
	// 幂等：同一 tag 已经开过就直接读回，不重复开。
	recs, err := s.loadReviews(ctx, id)
	if err != nil {
		return nil, err
	}
	for i := range recs.Refs {
		if recs.Refs[i].Tag == tag && recs.Refs[i].Number != "" {
			return &reviewView{
				Number: recs.Refs[i].Number, URL: recs.Refs[i].URL, State: recs.Refs[i].State,
				Merged: recs.Refs[i].Merged, Head: recs.Refs[i].Head, Base: recs.Refs[i].Base,
				Provider: recs.Refs[i].Provider, Repo: recs.Refs[i].Repo, OpenedAt: recs.Refs[i].OpenedAt,
			}, nil
		}
	}
	headBranch := deliveryBranch(id, v.Commits[0].No)
	if !binding.AutoPR {
		// 没开自动提交时，代码已在绑定分支上，没有可评审的差异；
		// 此时「评审」不是一个能凭空开出来的东西，如实说明该怎么走。
		return nil, fmt.Errorf("%w：项目未开启自动提交评审；代码已在 %s 上，没有可评审的差异。先开启自动提交评审，再用交付分支提评审", errBadRequest, baseBranchName(binding))
	}
	_, baseURL, token, err := s.credentialFor(ctx, binding.CredentialID)
	if err != nil {
		return nil, err
	}
	ref := scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}
	base := baseBranchName(binding)
	if base == "" {
		// 绑定没写分支：问仓库要默认分支，不替它假设 main。
		b, err := scm.DefaultBranch(ctx, scmHTTPClient, ref)
		if err != nil {
			return nil, err
		}
		base = b
	}
	if base == "" {
		return nil, fmt.Errorf("%w：仓库还没有默认分支（空仓库），无法发起评审", errBadRequest)
	}
	desc := reviewDescription(id, v, tag)
	rv, err := scm.CreateReview(ctx, scmHTTPClient, scm.ReviewRequest{
		Ref: ref, Head: headBranch, Base: base,
		Title: "交付 " + id + " " + tag, Body: desc,
	})
	if err != nil {
		// 失败落一条 failed，带平台原文；tag 不动（tag 是已发生的事实）。
		payload := map[string]any{
			"unit": id, "tag": tag, "commit": v.Commits[0].No, "error": err.Error(), "at": nowStamp(),
		}
		if _, appendErr := s.Log.AppendOp(ctx, id, "review/open/"+tag+"/failed",
			store.FactReviewFailed, c.Role.String(), payload); appendErr != nil {
			return nil, appendErr
		}
		s.publish(id, store.FactReviewFailed, map[string]any{"unit": id, "tag": tag})
		return nil, err
	}
	payload := map[string]any{
		"unit": id, "tag": tag, "commit": v.Commits[0].No,
		"provider": binding.Provider, "repo": binding.Repo,
		"number": rv.Number, "url": rv.URL, "head": headBranch, "base": base,
		"at": nowStamp(), "by": c.Role.String(),
	}
	if _, err := s.Log.AppendOp(ctx, id, "review/open/"+tag,
		store.FactReviewOpened, c.Role.String(), payload); err != nil {
		return nil, err
	}
	s.publish(id, store.FactReviewOpened, map[string]any{"unit": id, "tag": tag, "number": rv.Number})
	return &reviewView{
		Number: rv.Number, URL: rv.URL, State: rv.State, Merged: rv.Merged,
		Head: headBranch, Base: base, Provider: binding.Provider, Repo: binding.Repo,
		OpenedAt: nowStamp(),
	}, nil
}

// reviewDescription 生成 PR/MR 描述：要能让人在仓库里独立看懂这次交付。
//
// 内容来自账本（提交、测试、digest、工作项），不是凭印象写的摘要：
// 链接与数字都要能点开对回（SC-004、SC-006）。
func reviewDescription(unit string, v *store.View, tag string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## 交付 %s · %s\n\n", unit, tag)
	if len(v.Commits) > 0 {
		fmt.Fprintf(&b, "- 提交：`%s`\n", v.Commits[0].No)
		if d := v.Builds[v.Commits[0].No]; d != "" {
			fmt.Fprintf(&b, "- 制品 digest：`%s`\n", d)
		}
	}
	if v.Test != nil {
		fmt.Fprintf(&b, "- 测试：%d/%d（commit `%s`）\n", v.Test.Pass, v.Test.Total, v.Test.Commit)
	}
	b.WriteString("\n### 本次交付的工作项\n\n")
	any := false
	// Items 是 map，输出顺序必须稳定，否则同一交付两次生成的描述不一样。
	ids := make([]string, 0, len(v.Items))
	for id := range v.Items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		it := v.Items[id]
		line := "- [" + it.ID + "] " + it.Title
		if it.Source != nil && it.Source.Number != "" {
			line += " ← " + it.Source.URL
			if it.Source.URL == "" {
				line += "来自 Issue #" + it.Source.Number
			}
		}
		b.WriteString(line + "\n")
		any = true
	}
	if !any {
		b.WriteString("本轮交付没有工作项。\n")
	}
	return b.String()
}

// deliveryBranch 是自动评审时交付提交所在的分支。
//
// 与 internal/wf/repo_commit.go 用同一个命名：两处对不上，评审就指着一条不存在的分支。
func deliveryBranch(unit, commit string) string {
	return "i3/" + unit + "/" + commit
}

// baseBranchName 是评审的目标分支：绑定里写明的那个，没写则为空（由调用方问仓库）。
func baseBranchName(binding *store.RepoBinding) string {
	return strings.TrimSpace(binding.Branch)
}

// loadReviews 读单元账本并投影评审结论。
func (s *Server) loadReviews(ctx context.Context, id string) (*store.ReviewsView, error) {
	facts, err := s.Log.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	return store.ProjectReviews(id, facts)
}

// projectRepoForUnit 由单元反查所属项目的仓库绑定。
//
// 单元登记在共享账本上（units 日志不带 LEDGER_PREFIX 前缀）：隔离实例里读 s.Log
// 只会得到空的单元表，于是打 tag 后的自动评审整段被跳过、也不报错。
func (s *Server) projectRepoForUnit(ctx context.Context, unit string) (*store.RepoBinding, error) {
	facts, err := s.sharedLog().Load(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	uv, err := store.ProjectUnits(facts)
	if err != nil {
		return nil, err
	}
	proj := ""
	for _, u := range uv.Units {
		if u.ID == unit {
			proj = u.Proj
		}
	}
	if proj == "" {
		return nil, nil
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range pv.Projects {
		if p.ID == proj {
			return p.Repo, nil
		}
	}
	return nil, nil
}
