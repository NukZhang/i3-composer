package bff

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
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
	Unit         string             `json:"unit"`
	Tag          string             `json:"tag,omitempty"`
	Commit       string             `json:"commit,omitempty"`
	Review       *reviewView        `json:"review"`
	Preparation  *reviewPreparation `json:"preparation,omitempty"`
	CheckedAt    string             `json:"checkedAt,omitempty"`
	CheckedError string             `json:"checkedError,omitempty"`
}

type reviewView struct {
	Tag       string `json:"tag,omitempty"`
	Number    string `json:"number,omitempty"`
	URL       string `json:"url,omitempty"`
	State     string `json:"state,omitempty"`
	Merged    bool   `json:"merged"`
	Head      string `json:"head,omitempty"`
	Base      string `json:"base,omitempty"`
	HeadSHA   string `json:"headSha,omitempty"`
	Mergeable *bool  `json:"mergeable,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Repo      string `json:"repo,omitempty"`
	OpenedAt  string `json:"openedAt,omitempty"`
	ReadAt    string `json:"readAt,omitempty"`
	Failed    string `json:"failed,omitempty"`
	FailedAt  string `json:"failedAt,omitempty"`
}

type reviewPreparation struct {
	State       string `json:"state"`
	Head        string `json:"head"`
	Base        string `json:"base,omitempty"`
	Subdir      string `json:"subdir,omitempty"`
	CodeVersion string `json:"codeVersion,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// unitReview 读回评审结论：账本 + 现场状态（GET）。
func (s *Server) unitReview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	ctx := r.Context()
	facts, err := s.Log.Load(ctx, id)
	if err != nil {
		return err
	}
	recs, err := store.ProjectReviews(id, facts)
	if err != nil {
		return err
	}
	v, err := store.Project(id, facts)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	resp := reviewResponse{Unit: id}
	cur := recs.CurrentReview()
	if len(v.Commits) > 0 && v.Commits[0].Tag != "" {
		commit := v.Commits[0]
		resp.Tag, resp.Commit = commit.Tag, commit.No
		if recorded := recordedReviewForTag(recs, commit.Tag); recorded != nil {
			if cur == nil || cur.Tag != commit.Tag {
				cur = recorded
			}
		} else {
			resp.Preparation, err = s.readReviewPreparation(ctx, id, v)
			if err != nil {
				return err
			}
		}
	}
	if cur != nil {
		resp.Review = &reviewView{
			Tag: cur.Tag, Number: cur.Number, URL: cur.URL, State: cur.State, Merged: cur.Merged,
			Head: cur.Head, Base: cur.Base, Provider: cur.Provider, Repo: cur.Repo,
			HeadSHA: cur.HeadSHA, Mergeable: cur.Mergeable,
			OpenedAt: cur.OpenedAt, ReadAt: cur.ReadAt, Failed: cur.Failed, FailedAt: cur.FailedAt,
		}
	}
	if resp.Review == nil || resp.Review.Number == "" || resp.Review.Provider == "" {
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	if cur.Provider == gitcred.GiteeProvider {
		s.refreshGiteeReview(ctx, c, id, v, cur, &resp)
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	// 现场读平台。读失败时保留账本里的最后结论，并带 checkedError——
	// 不把「读不到」写成「状态变了」。
	binding, err := s.resolveEffectiveUnitRepo(r.Context(), id)
	if err != nil || binding == nil {
		resp.CheckedAt, resp.CheckedError = nowStamp(), "项目还没有绑定仓库"
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	if binding.Provider != cur.Provider || (cur.Repo != "" && binding.Repo != cur.Repo) {
		resp.CheckedAt, resp.CheckedError = nowStamp(), "仓库已换绑，保留原评审记录"
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	ref, err := s.unitRepoRef(r.Context(), binding)
	if err != nil {
		resp.CheckedAt, resp.CheckedError = nowStamp(), err.Error()
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	rv, err := scm.GetReview(r.Context(), scmHTTPClient, scm.ReviewRef{
		Ref:    ref,
		Number: resp.Review.Number,
	})
	resp.CheckedAt = nowStamp()
	if err != nil {
		resp.CheckedError = err.Error()
		writeJSON(w, http.StatusOK, resp)
		return nil
	}
	stamp, err := s.applyReviewRead(ctx, id, c.Role.String(), rv, cur, nil, facts)
	if err != nil {
		return err
	}
	if stamp != "" {
		resp.Review.State, resp.Review.Merged, resp.Review.ReadAt = rv.State, rv.Merged, stamp
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// 首次观察使用历史操作键。关闭、重开后再次关闭是新变化，按读前快照区分，
// 同一快照的手动与自动刷新仍只写一次。
func transitionOp(facts []store.Fact, key string) string {
	if store.HasOp(facts, key) {
		return fmt.Sprintf("%s/after/%d", key, len(facts))
	}
	return key
}

func (s *Server) applyReviewRead(ctx context.Context, id, actor string, rv scm.Review, cur *store.ReviewRef, extra map[string]any, facts []store.Fact) (string, error) {
	if rv.Number == "" || rv.Number != cur.Number {
		return "", store.ErrSnapshotChanged
	}
	gitee := cur.Provider == gitcred.GiteeProvider
	if rv.State == cur.State && rv.Merged == cur.Merged && (!gitee || sameMergeability(rv.Mergeable, cur.Mergeable)) {
		if gitee {
			return "", checkReleaseSnapshot(ctx, s.Log, id, len(facts))
		}
		return "", nil
	}
	stamp := nowStamp()
	payload := map[string]any{"unit": id, "number": rv.Number, "state": rv.State, "merged": rv.Merged, "at": stamp, "headSha": rv.HeadSHA, "mergeable": rv.Mergeable}
	if gitee {
		payload["project"], payload["tag"], payload["repoId"] = cur.Project, cur.Tag, cur.RepoID
	}
	for k, v := range extra {
		payload[k] = v
	}
	op := transitionOp(facts, "review/read/"+rv.Number+"/"+rv.State)
	f, err := s.Log.AppendOp(ctx, id, op, store.FactReviewRead, actor, payload, store.AppendCondition{AfterSeq: len(facts)})
	if err != nil || f.Seq <= len(facts) {
		return "", err
	}
	s.publish(id, store.FactReviewRead, map[string]any{"unit": id, "state": rv.State})
	return stamp, nil
}

func (s *Server) readReviewPreparation(ctx context.Context, id string, v *store.View) (*reviewPreparation, error) {
	unit, err := s.registeredUnit(ctx, id)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if domain.ParseKind(unit.Kind) != domain.KindPBC {
		return nil, nil
	}
	binding, err := s.resolveEffectiveUnitRepo(ctx, id)
	if err != nil || binding == nil || binding.AutoPR {
		return nil, err
	}
	if binding.Provider == gitcred.GiteeProvider {
		return s.readGiteeReviewPreparation(ctx, unit, *binding.RepoBinding, v)
	}
	commit := v.Commits[0]
	req, err := s.deliveryReviewTarget(ctx, binding, id, commit.No)
	prep := &reviewPreparation{
		Head: req.Head, Base: req.Base, Subdir: binding.Subdir, CodeVersion: commit.Tree[domain.Code],
	}
	if err == nil {
		// 丢应答后，原评审可能已存在，即使交付分支已在合并后删除。
		existing, lookupErr := findDeliveryReview(ctx, req, deliveryReviewMarker(s.Log.Prefix(), id, commit.Tag, commit))
		switch {
		case lookupErr != nil:
			err = lookupErr
		case existing != nil:
			prep.State = "existing"
		default:
			code, _ := domain.Find(v.Versions, domain.Code, prep.CodeVersion)
			err = checkPreparedDelivery(ctx, req, binding.Subdir, code, commit.Tag)
		}
	}
	switch {
	case errors.Is(err, errBadRequest):
		prep.State, prep.Reason = "blocked", strings.TrimPrefix(err.Error(), errBadRequest.Error()+"：")
	case err != nil:
		prep.State, prep.Reason = "unknown", err.Error()
	case prep.State == "":
		prep.State = "ready"
	}
	return prep, nil
}

// openUnitReview 手动发起评审（POST）。
//
// 打 tag 后的自动路径（T040）也调同一个 openReviewForUnit，
// 这样手动与自动只有一条实现，不会出现「自动开出来的评审和手动的不一样」。
func (s *Server) openUnitReview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	var in struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	id := r.PathValue("id")
	rv, err := s.openReviewForUnit(r, c, id, strings.TrimSpace(in.Tag), true)
	if err != nil {
		// 前置不满足时说明如何准备交付分支；平台错误带原文。
		if errors.Is(err, scm.ErrGiteeReviewPermission) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return nil
		}
		if errors.Is(err, scm.ErrGiteeReviewConflict) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return nil
		}
		if errors.Is(err, errBadRequest) || errors.Is(err, errNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusCreated, reviewResponse{Unit: id, Tag: in.Tag, Review: rv})
	return nil
}

// openReviewForUnit 是发起的唯一路径。返回的 *reviewView 不含账本状态，只含平台结论。
func (s *Server) openReviewForUnit(r *http.Request, c reqCtx, id, tag string, manual bool) (*reviewView, error) {
	ctx := r.Context()
	if tag == "" {
		return nil, fmt.Errorf("%w：请指定已打好的 tag", errBadRequest)
	}
	unit, err := s.registeredUnit(ctx, id)
	if err != nil {
		return nil, err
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
	binding, err := s.resolveEffectiveUnitRepo(ctx, id)
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, fmt.Errorf("%w：项目还没有绑定仓库", errBadRequest)
	}
	if !manual && !binding.AutoPR {
		// tag 已落账，期间关闭自动评审就按最新绑定停止自动写入。
		return nil, nil
	}
	if binding.Provider == gitcred.GiteeProvider {
		if !manual || s.giteeWrite == nil {
			return nil, fmt.Errorf("%w：%w", errBadRequest, gitcred.ErrGiteeReadOnly)
		}
		if err := c.requireSigned(); err != nil {
			return nil, err
		}
		return s.openGiteeReview(ctx, c, unit, *binding.RepoBinding, v)
	}
	// 幂等：同一 tag 已经开过就直接读回，不重复开。
	recs, err := s.loadReviews(ctx, id)
	if err != nil {
		return nil, err
	}
	if recorded := recordedReviewForTag(recs, tag); recorded != nil {
		return &reviewView{
			Number: recorded.Number, URL: recorded.URL, State: recorded.State, Merged: recorded.Merged,
			Head: recorded.Head, Base: recorded.Base, Provider: recorded.Provider, Repo: recorded.Repo, OpenedAt: recorded.OpenedAt,
		}, nil
	}
	commit := v.Commits[0]
	req, err := s.deliveryReviewTarget(ctx, binding, id, commit.No)
	if err != nil {
		return nil, err
	}
	// 使用 tag 固定的身份，工作项说明后续更新时也能查回已经提交的评审。
	marker := deliveryReviewMarker(s.Log.Prefix(), id, tag, commit)
	req.Title = "交付 " + id + " " + tag
	req.Body = reviewDescription(id, v, tag) + "\n" + marker + "\n"
	rv, err := findDeliveryReview(ctx, req, marker)
	if err != nil {
		return nil, err
	}
	if rv == nil {
		if manual {
			code, _ := domain.Find(v.Versions, domain.Code, commit.Tree[domain.Code])
			if err := checkPreparedDelivery(ctx, req, binding.Subdir, code, tag); err != nil {
				if len(code.Files) == 0 {
					return nil, err
				}
				return nil, fmt.Errorf("%w。请从目标分支 %s 准备交付分支 %s，并提交 tag %s 对应的代码版本 %s",
					err, req.Base, req.Head, tag, code.V)
			}
		}
		created, createErr := scm.CreateReview(ctx, scmHTTPClient, req)
		if createErr == nil && (created.Number == "0" || created.URL == "" || created.State == "unknown") {
			createErr = fmt.Errorf("平台未返回可核对的评审编号、链接与状态")
		}
		if createErr == nil {
			rv = &created
		} else {
			// 冲突或超时都可能已经在平台开成。只读回确认，不在同一次请求再写。
			var lookupErr error
			rv, lookupErr = scm.FindDeliveryReview(ctx, scmHTTPClient, req, marker)
			if rv == nil {
				err = createErr
				if lookupErr != nil {
					err = fmt.Errorf("%w；暂无法核对远端评审：%v", createErr, lookupErr)
				}
			}
		}
	}
	if err != nil {
		return nil, s.recordReviewFailure(ctx, c, id, commit, err)
	}
	payload := map[string]any{
		"unit": id, "tag": tag, "commit": commit.No,
		"provider": binding.Provider, "repo": binding.Repo,
		"number": rv.Number, "url": rv.URL, "head": req.Head, "base": req.Base,
		"at": nowStamp(), "by": c.Role.String(),
	}
	fact, err := s.Log.AppendOp(ctx, id, "review/open/"+tag, store.FactReviewOpened, c.Role.String(), payload)
	if err != nil {
		return nil, err
	}
	var recorded reviewView
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return nil, err
	}
	if recorded.Number != rv.Number || recorded.Repo != binding.Repo || recorded.Provider != binding.Provider {
		return nil, fmt.Errorf("同一 tag 已记录另一条评审，请核对原记录 #%s", recorded.Number)
	}
	if rv.State != "open" {
		if _, err := s.Log.AppendOp(ctx, id, "review/read/"+rv.Number+"/"+rv.State,
			store.FactReviewRead, c.Role.String(), map[string]any{
				"unit": id, "number": rv.Number, "state": rv.State, "merged": rv.Merged, "at": nowStamp(),
			}); err != nil {
			return nil, err
		}
	}
	s.publish(id, store.FactReviewOpened, map[string]any{"unit": id, "tag": tag, "number": rv.Number})
	return &reviewView{
		Number: rv.Number, URL: rv.URL, State: rv.State, Merged: rv.Merged,
		Head: req.Head, Base: req.Base, Provider: binding.Provider, Repo: binding.Repo,
		OpenedAt: nowStamp(),
	}, nil
}

func (s *Server) recordReviewFailure(ctx context.Context, c reqCtx, id string, commit domain.Commit, cause error, condition ...store.AppendCondition) error {
	// 这是已通过授权的尝试结果。tag 是已发生的事实，失败另记。
	payload := map[string]any{"unit": id, "tag": commit.Tag, "commit": commit.No, "error": cause.Error(), "at": nowStamp()}
	if _, err := s.Log.AppendOp(ctx, id, "review/open/"+commit.Tag+"/failed", store.FactReviewFailed, c.Role.String(), payload, condition...); err != nil {
		return err
	}
	s.publish(id, store.FactReviewFailed, map[string]any{"unit": id, "tag": commit.Tag})
	return cause
}

func recordedReviewForTag(recs *store.ReviewsView, tag string) *store.ReviewRef {
	for i := range recs.Refs {
		if recs.Refs[i].Tag == tag && recs.Refs[i].Number != "" {
			return &recs.Refs[i]
		}
	}
	return nil
}

func (s *Server) deliveryReviewTarget(ctx context.Context, binding *effectiveUnitRepo, unit, commit string) (scm.ReviewRequest, error) {
	req := scm.ReviewRequest{Head: deliveryBranch(unit, commit), Base: baseBranchName(binding.RepoBinding)}
	ref, err := s.unitRepoRef(ctx, binding)
	if err != nil {
		return req, err
	}
	req.Ref = ref
	if req.Base == "" {
		// 老绑定可能没写分支，仓库的默认分支也可能不是 main。
		req.Base, err = scm.DefaultBranch(ctx, scmHTTPClient, req.Ref)
		if err != nil {
			return req, err
		}
	}
	if req.Base == "" {
		return req, fmt.Errorf("%w：仓库还没有默认分支（空仓库），无法发起评审", errBadRequest)
	}
	if req.Head == req.Base {
		return req, fmt.Errorf("%w：目标分支 %s 与交付分支同名，请在项目绑定中指定目标分支", errBadRequest, req.Base)
	}
	return req, nil
}

func findDeliveryReview(ctx context.Context, req scm.ReviewRequest, marker string) (*scm.Review, error) {
	rv, err := scm.FindDeliveryReview(ctx, scmHTTPClient, req, marker)
	if err != nil {
		return nil, fmt.Errorf("核对远端评审失败：%w", err)
	}
	return rv, nil
}

func checkPreparedDelivery(ctx context.Context, req scm.ReviewRequest, subdir string, code domain.Version, tag string) error {
	if len(code.Files) == 0 {
		return fmt.Errorf("%w：tag %s 缺少可核对的代码制品，请恢复该版本的源码后再发起评审", errBadRequest, tag)
	}
	target, err := scm.BranchHeadAt(ctx, scmHTTPClient, req.Ref, req.Base)
	if err != nil {
		return fmt.Errorf("读取目标分支 %s 失败：%w", req.Base, err)
	}
	if target.Empty {
		return fmt.Errorf("%w：目标分支 %s 没有可核对的提交，请先准备目标分支", errBadRequest, req.Base)
	}
	source, err := scm.BranchHeadAt(ctx, scmHTTPClient, req.Ref, req.Head)
	if err != nil {
		return fmt.Errorf("读取交付分支 %s 失败：%w", req.Head, err)
	}
	if source.Empty {
		return fmt.Errorf("%w：交付分支不存在", errBadRequest)
	}
	if source.Commit == target.Commit {
		return fmt.Errorf("%w：交付分支与目标分支指向同一提交", errBadRequest)
	}
	path, err := compareDeliveryCode(ctx, req.Ref, subdir, source.Commit, code.Files)
	if err != nil {
		return fmt.Errorf("无法核对 %s：%w", path, err)
	}
	if path != "" {
		return fmt.Errorf("%w：交付分支的 %s 与 tag 源码不一致", errBadRequest, path)
	}
	latest, err := scm.BranchHeadAt(ctx, scmHTTPClient, req.Ref, req.Head)
	if err != nil {
		return fmt.Errorf("复核交付分支 %s 失败：%w", req.Head, err)
	}
	if latest.Commit != source.Commit {
		return fmt.Errorf("%w：交付分支 %s 在核对期间已更新，请检查后重试", errBadRequest, req.Head)
	}
	return nil
}

func deliveryReviewMarker(prefix, unit, tag string, commit domain.Commit) string {
	return fmt.Sprintf("<!-- i3-delivery:%x -->", sha256.Sum256([]byte(strings.Join(
		[]string{prefix, unit, tag, commit.No, commit.TreeSHA, commit.Digest}, "\x00"))))
}

func compareDeliveryCode(ctx context.Context, ref scm.Ref, subdir, sha string, files map[string]string) (string, error) {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	// 按提交 SHA 读取，避免分支移动时拼出混合版本。
	for _, path := range paths {
		repoPath := joinSubdir(subdir, path)
		raw, err := scm.File(ctx, scmHTTPClient, ref, sha, repoPath)
		if err != nil {
			return repoPath, err
		}
		if string(raw) != files[path] {
			return repoPath, nil
		}
	}
	return "", nil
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

// 保留打 tag 时的调用入口，绑定选择与手动评审一致。
func (s *Server) projectRepoForUnit(ctx context.Context, unit string) (*store.RepoBinding, error) {
	b, err := s.resolveEffectiveUnitRepo(ctx, unit)
	if b == nil {
		return nil, err
	}
	return b.RepoBinding, nil
}

func (s *Server) projectRepoForProject(ctx context.Context, proj string) (*store.RepoBinding, error) {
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
