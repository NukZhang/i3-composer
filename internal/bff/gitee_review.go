package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (target *giteeWriteTarget) authorizesReview(project, head string, binding store.RepoBinding) bool {
	return target != nil && target.ReviewBase != "" && target.Project == project && target.Branch == head &&
		binding.Provider == gitcred.GiteeProvider && !binding.AutoPR && strings.EqualFold(target.Repo, binding.Repo) &&
		target.CredentialID == binding.CredentialID &&
		(binding.Branch == "" || binding.Branch == target.ReviewBase || binding.Branch == head)
}

func (s *Server) giteeReviewRequest(ctx context.Context, project, head string, binding store.RepoBinding) (scm.ReviewRequest, error) {
	target := s.giteeWrite
	if !target.authorizesReview(project, head, binding) {
		return scm.ReviewRequest{}, ErrForbidden
	}
	meta, baseURL, token, err := s.credentialFor(ctx, binding.CredentialID)
	if err != nil || meta.Provider != gitcred.GiteeProvider {
		return scm.ReviewRequest{}, scm.ErrGiteeReviewPermission
	}
	return scm.ReviewRequest{
		Ref:  scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: target.Repo, Token: token},
		Head: head, Base: target.ReviewBase, GiteeRepoID: target.RepoID,
	}, nil
}

func (target *giteeWriteTarget) reviewSource(facts []store.Fact, binding store.RepoBinding) string {
	var source string
	var authorized bool
	// 同一绑定可在目标和任务分支间切换。任务分支上的新回执须接续该目标派生的已回读提交。
	for _, fact := range facts {
		var p struct {
			ID, Provider, Repo, Branch, Base, BaseSHA, RepoCommit, RequestDigest string
			RepoID                                                               int64
		}
		switch fact.Type {
		case store.FactProjectCreated, store.FactProjectRepoBound, store.FactProjectRepoUnbound:
			var change struct {
				ID   string
				Repo *store.RepoBinding
			}
			if json.Unmarshal(fact.Payload, &change) == nil && change.ID == target.Project {
				authorized = change.Repo != nil && target.authorizesReview(change.ID, target.Branch, *change.Repo) && change.Repo.Subdir == binding.Subdir
				if !authorized {
					source = ""
				}
			}
		case store.FactRepoCommitted:
			if !authorized || !strings.HasPrefix(fact.OpID, "gitee/repo/commit/") || json.Unmarshal(fact.Payload, &p) != nil || p.ID != target.Project ||
				p.Provider != gitcred.GiteeProvider || p.RepoID != target.RepoID || p.Branch != target.Branch {
				continue
			}
			// 回执里的仓库路径、父提交和操作摘要同时存在，才能区分旧式自动提交事实。
			if !strings.EqualFold(p.Repo, target.Repo) ||
				!fullGitSHA.MatchString(p.BaseSHA) || !fullGitSHA.MatchString(p.RepoCommit) || p.RequestDigest == "" ||
				(p.Base != target.ReviewBase && (p.Base != target.Branch || source == "" || !strings.EqualFold(p.BaseSHA, source))) {
				source = ""
				continue
			}
			source = p.RepoCommit
		}
	}
	return source
}

func (s *Server) readGiteeReviewPreparation(ctx context.Context, unit store.Unit, binding store.RepoBinding, v *store.View) (*reviewPreparation, error) {
	commit := v.Commits[0]
	head := deliveryBranch(unit.ID, commit.No)
	if !s.giteeWrite.authorizesReview(unit.Proj, head, binding) {
		return nil, nil
	}
	code, _ := domain.Find(v.Versions, domain.Code, commit.Tree[domain.Code])
	prep := &reviewPreparation{Head: head, Base: s.giteeWrite.ReviewBase, Subdir: binding.Subdir, CodeVersion: code.V}
	req, err := s.giteeReviewRequest(ctx, unit.Proj, head, binding)
	if err == nil {
		facts, _, _, stateErr := s.giteeCommitProjectState(ctx, unit.Proj, binding)
		err = stateErr
		req.HeadSHA = s.giteeWrite.reviewSource(facts, binding)
	}
	if err == nil {
		var found *scm.Review
		found, err = s.findPreparedGiteeReview(ctx, req, binding.Subdir, code.Files, deliveryReviewMarker(s.Log.Prefix(), unit.ID, commit.Tag, commit))
		if err == nil {
			prep.State = "ready"
			if found != nil {
				prep.State = "existing"
			}
		}
	}
	if err != nil {
		prep.State, prep.Reason = "unknown", err.Error()
		if errors.Is(err, errBadRequest) || errors.Is(err, scm.ErrGiteeReviewConflict) {
			prep.State = "blocked"
		}
	}
	return prep, nil
}

func (s *Server) findPreparedGiteeReview(ctx context.Context, req scm.ReviewRequest, subdir string, files map[string]string, marker string) (*scm.Review, error) {
	if req.HeadSHA == "" || len(files) == 0 {
		return nil, fmt.Errorf("%w：缺少当前目标分支对应的 Gitee 提交回执或 tag 源码", errBadRequest)
	}
	found, err := findDeliveryReview(ctx, req, marker)
	if err != nil {
		return nil, err
	}
	if found == nil {
		if err := scm.VerifyGiteeReviewBranches(ctx, scmHTTPClient, req); err != nil {
			return nil, err
		}
	} else if found.State == "open" {
		if err := scm.VerifyGiteeReviewSource(ctx, scmHTTPClient, req); err != nil {
			return nil, err
		}
	}
	path, err := compareDeliveryCode(ctx, req.Ref, subdir, req.HeadSHA, files)
	if err != nil {
		return nil, fmt.Errorf("无法核对 Gitee 提交源码 %s：%w", path, err)
	}
	if path != "" {
		return nil, fmt.Errorf("%w：源码 %s 与 tag 固化的交付不一致", scm.ErrGiteeReviewConflict, path)
	}
	return found, nil
}

func (s *Server) openGiteeReview(ctx context.Context, c reqCtx, unit store.Unit, binding store.RepoBinding, v *store.View) (*reviewView, error) {
	commit := v.Commits[0]
	req, err := s.giteeReviewRequest(ctx, unit.Proj, deliveryBranch(unit.ID, commit.No), binding)
	if err != nil {
		return nil, err
	}
	facts, err := s.Log.Load(ctx, unit.ID)
	if err != nil {
		return nil, err
	}
	if len(facts) != v.Seq {
		return nil, store.ErrSnapshotChanged
	}
	if commit.Digest == "" || !(releaseReviewSnapshot{commit: commit, facts: facts}).pinsTag(commit.Tag) {
		return nil, fmt.Errorf("%w：缺少 tag 固化的提交树和构建摘要", errBadRequest)
	}
	reviews, err := store.ProjectReviews(unit.ID, facts)
	if err != nil {
		return nil, err
	}
	if recorded := recordedReviewForTag(reviews, commit.Tag); recorded != nil {
		view := &reviewView{Tag: recorded.Tag, Number: recorded.Number, URL: recorded.URL,
			Provider: recorded.Provider, Repo: recorded.Repo, Head: recorded.Head, Base: recorded.Base, HeadSHA: recorded.HeadSHA,
			OpenedAt: recorded.OpenedAt, ReadAt: recorded.ReadAt, State: recorded.State, Merged: recorded.Merged, Mergeable: recorded.Mergeable}
		if err := s.readGiteeReviewStatus(ctx, c, unit.ID, v, recorded, view); err != nil {
			return nil, err
		}
		return view, nil
	}
	projectFacts, _, bindingSeq, err := s.giteeCommitProjectState(ctx, unit.Proj, binding)
	if err != nil {
		return nil, err
	}
	req.HeadSHA = s.giteeWrite.reviewSource(projectFacts, binding)
	marker := deliveryReviewMarker(s.Log.Prefix(), unit.ID, commit.Tag, commit)
	req.Title = "交付 " + unit.ID + " " + commit.Tag
	req.Body = reviewDescription(unit.ID, v, commit.Tag) + "\n" + marker + "\n"
	code, _ := domain.Find(v.Versions, domain.Code, commit.Tree[domain.Code])
	rv, err := s.findPreparedGiteeReview(ctx, req, binding.Subdir, code.Files, marker)
	if err != nil {
		return nil, err
	}
	checkAuthority := func(ctx context.Context) error {
		projectFacts, _, seq, err := s.giteeCommitProjectState(ctx, unit.Proj, binding)
		if err != nil {
			return err
		}
		current, err := s.giteeReviewRequest(ctx, unit.Proj, req.Head, binding)
		if err != nil {
			return err
		}
		if seq != bindingSeq || current.Token != req.Token || !strings.EqualFold(s.giteeWrite.reviewSource(projectFacts, binding), req.HeadSHA) {
			return store.ErrSnapshotChanged
		}
		registered, err := s.registeredUnit(ctx, unit.ID)
		if err != nil {
			return err
		}
		if registered.Proj != unit.Proj || domain.ParseKind(registered.Kind) != domain.KindPBC {
			return store.ErrSnapshotChanged
		}
		return nil
	}
	if rv == nil {
		key := giteeReviewClaimKey(s.Log.Prefix(), unit.Proj, unit.ID, commit.Tag)
		claim := newGiteeReviewClaim(req)
		var claimed bool
		req.ClaimGiteeReview = func(ctx context.Context) error {
			if err := checkAuthority(ctx); err != nil {
				return err
			}
			if err := checkReleaseSnapshot(ctx, s.Log, unit.ID, v.Seq); err != nil {
				return err
			}
			err := claim.acquire(ctx, s.Log, key)
			claimed = err == nil
			return err
		}
		created, createErr := scm.CreateReview(ctx, scmHTTPClient, req)
		if claimed && errors.Is(createErr, scm.ErrGiteeReviewCreateDenied) {
			claim.markDenied(ctx, s.Log, key)
			return nil, createErr
		}
		if createErr != nil && !errors.Is(createErr, scm.ErrGiteeReviewUnknown) {
			return nil, createErr
		}
		// 浏览器取消不等于 Gitee 没接单。保留有时限的回读和落账机会。
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
		defer cancel()
		ctx = readCtx
		if created.Number != "" {
			rv, err = readGiteeReview(ctx, req, created.Number, "", marker)
		} else {
			rv, err = findDeliveryReview(ctx, req, marker)
			if err == nil && rv == nil {
				err = createErr
			}
		}
		if err == nil && rv.State == "open" {
			err = scm.VerifyGiteeReviewSource(ctx, scmHTTPClient, req)
		}
		if err != nil {
			if claimed && !errors.Is(err, scm.ErrGiteeReviewPermission) && !errors.Is(err, scm.ErrGiteeReviewConflict) {
				return nil, s.recordReviewFailure(ctx, c, unit.ID, commit, err, store.AppendCondition{AfterSeq: v.Seq})
			}
			return nil, err
		}
	}
	if err := checkAuthority(ctx); err != nil {
		return nil, err
	}
	stamp := nowStamp()
	ref := store.ReviewRef{Unit: unit.ID, Tag: commit.Tag, Commit: commit.No, Project: unit.Proj, RepoID: req.GiteeRepoID,
		Provider: binding.Provider, Repo: req.Repo, Number: rv.Number, URL: rv.URL, Head: req.Head,
		Base: req.Base, HeadSHA: req.HeadSHA, State: rv.State, Merged: rv.Merged, Mergeable: rv.Mergeable, ReadAt: stamp}
	type opening struct {
		store.ReviewRef
		At          string `json:"at"`
		Observation string `json:"observation"`
	}
	// AppendOp 可以返回另一个 BFF 的先到事实。通知和响应都以实际落账内容为准。
	payload := opening{ref, stamp, rand.Text()}
	fact, err := s.Log.AppendOp(ctx, unit.ID, "review/open/"+commit.Tag, store.FactReviewOpened, c.Role.String(), payload,
		store.AppendCondition{AfterSeq: v.Seq})
	if err != nil {
		return nil, err
	}
	var recorded opening
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return nil, err
	}
	if recorded.Project != ref.Project || recorded.RepoID != ref.RepoID || recorded.Number != ref.Number || recorded.URL != ref.URL ||
		recorded.Head != ref.Head || recorded.Base != ref.Base || recorded.HeadSHA != ref.HeadSHA {
		return nil, scm.ErrGiteeReviewConflict
	}
	if recorded.Observation == payload.Observation {
		s.publish(unit.ID, store.FactReviewOpened, map[string]any{"unit": unit.ID, "tag": commit.Tag, "number": recorded.Number})
	}
	return &reviewView{Tag: recorded.Tag, Number: recorded.Number, URL: recorded.URL, State: recorded.State, Merged: recorded.Merged,
		Head: recorded.Head, Base: recorded.Base, HeadSHA: recorded.HeadSHA, Mergeable: recorded.Mergeable, Provider: recorded.Provider,
		Repo: recorded.Repo, OpenedAt: recorded.At, ReadAt: recorded.ReadAt}, nil
}

func readGiteeReview(ctx context.Context, req scm.ReviewRequest, number, url, marker string) (*scm.Review, error) {
	rv, err := scm.GetReview(ctx, scmHTTPClient, scm.ReviewRef{Ref: req.Ref, Number: number, GiteeRepoID: req.GiteeRepoID})
	if err != nil {
		return nil, err
	}
	if (url != "" && rv.URL != url) || !rv.MatchesDelivery(req.Head, req.Base, marker) || !strings.EqualFold(rv.HeadSHA, req.HeadSHA) {
		return nil, scm.ErrGiteeReviewConflict
	}
	return &rv, nil
}

func (s *Server) refreshGiteeReview(ctx context.Context, c reqCtx, id string, v *store.View, cur *store.ReviewRef, resp *reviewResponse) {
	resp.CheckedAt = nowStamp()
	if err := s.readGiteeReviewStatus(ctx, c, id, v, cur, resp.Review); err != nil {
		// 历史事实留在账本。当前响应不能把读回失败或源提交变化展示成已合并。
		resp.Review.State, resp.Review.Merged, resp.Review.Mergeable = "unknown", false, nil
		resp.CheckedError = err.Error()
	}
}

func (s *Server) readGiteeReviewStatus(ctx context.Context, c reqCtx, id string, v *store.View, cur *store.ReviewRef, view *reviewView) error {
	if !c.Signed || len(v.Commits) == 0 || v.Commits[0].Tag != cur.Tag || v.Commits[0].No != cur.Commit || !fullGitSHA.MatchString(cur.HeadSHA) {
		return scm.ErrGiteeReviewConflict
	}
	unit, err := s.registeredUnit(ctx, id)
	if err != nil {
		return err
	}
	binding, err := s.projectRepoForProject(ctx, unit.Proj)
	if err != nil {
		return err
	}
	if binding == nil || binding.Provider != gitcred.GiteeProvider || unit.Proj != cur.Project || !strings.EqualFold(binding.Repo, cur.Repo) {
		return scm.ErrGiteeReviewConflict
	}
	projectFacts, _, bindingSeq, err := s.giteeCommitProjectState(ctx, unit.Proj, *binding)
	if err != nil {
		return err
	}
	req, err := s.giteeReviewRequest(ctx, unit.Proj, deliveryBranch(id, cur.Commit), *binding)
	if err != nil {
		return err
	}
	if req.Head != cur.Head || req.Base != cur.Base || req.GiteeRepoID != cur.RepoID {
		return scm.ErrGiteeReviewConflict
	}
	req.HeadSHA = s.giteeWrite.reviewSource(projectFacts, *binding)
	if !strings.EqualFold(req.HeadSHA, cur.HeadSHA) {
		return scm.ErrGiteeReviewConflict
	}
	rv, err := readGiteeReview(ctx, req, cur.Number, cur.URL, deliveryReviewMarker(s.Log.Prefix(), id, cur.Tag, v.Commits[0]))
	if err != nil {
		return err
	}
	if rv.State == "open" {
		if err := scm.VerifyGiteeReviewSource(ctx, scmHTTPClient, req); err != nil {
			return err
		}
	}
	current, err := s.giteeReviewRequest(ctx, unit.Proj, req.Head, *binding)
	if err != nil {
		return err
	}
	projectFacts, _, seq, err := s.giteeCommitProjectState(ctx, unit.Proj, *binding)
	if err != nil || seq != bindingSeq || current.Token != req.Token || !strings.EqualFold(s.giteeWrite.reviewSource(projectFacts, *binding), req.HeadSHA) {
		return store.ErrSnapshotChanged
	}
	if rv.State == cur.State && rv.Merged == cur.Merged && sameMergeability(rv.Mergeable, cur.Mergeable) {
		return checkReleaseSnapshot(ctx, s.Log, id, v.Seq)
	}
	stamp := nowStamp()
	if _, err := s.Log.Append(ctx, id, store.FactReviewRead, c.Role.String(), map[string]any{
		"unit": id, "number": rv.Number, "state": rv.State, "merged": rv.Merged, "mergeable": rv.Mergeable,
		"project": cur.Project, "tag": cur.Tag, "repoId": cur.RepoID, "at": stamp,
	}, store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return err
	}
	view.State, view.Merged, view.Mergeable, view.ReadAt = rv.State, rv.Merged, rv.Mergeable, stamp
	s.publish(id, store.FactReviewRead, map[string]any{"unit": id, "state": rv.State})
	return nil
}

func sameMergeability(a, b *bool) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
