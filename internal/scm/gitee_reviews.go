package scm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

var (
	ErrGiteeReviewPermission = errors.New("Gitee 未授权此仓库或 PR 操作，请核对当前绑定凭据")
	// 只有创建 POST 的明确拒绝能证明这一次没有创建 PR。
	ErrGiteeReviewCreateDenied = fmt.Errorf("创建 Gitee PR 被拒绝：%w", ErrGiteeReviewPermission)
	ErrGiteeReviewConflict     = errors.New("Gitee PR 或源分支与已回读的交付提交不符，请在仓库核对")
	ErrGiteeReviewUnknown      = errors.New("Gitee PR 创建结果暂时无法确认，请重试回读或到仓库核对")
)

func GiteeReviewBase(branch string) bool {
	if branch == "." || branch == "@" || !fs.ValidPath(branch) || strings.Contains(branch, "..") ||
		strings.ContainsAny(branch, `~^:?*[\%`) || strings.Contains(branch, "@{") ||
		strings.ContainsFunc(branch, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return false
	}
	for part := range strings.SplitSeq(branch, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(strings.ToLower(part), ".lock") {
			return false
		}
	}
	return true
}

type giteeReviewRow struct {
	Number         int          `json:"number"`
	URL            string       `json:"html_url"`
	Body           string       `json:"body"`
	State          string       `json:"state"`
	MergedAt       string       `json:"merged_at"`
	MergeCommitSHA string       `json:"merge_commit_sha"`
	Mergeable      *bool        `json:"mergeable"`
	Head           reviewBranch `json:"head"`
	Base           reviewBranch `json:"base"`
}

func giteeReviewError(err error) error {
	if hasHTTPStatus(err, http.StatusUnauthorized) || hasHTTPStatus(err, http.StatusForbidden) {
		return ErrGiteeReviewPermission
	}
	return err
}

func giteeReviewRepository(ctx context.Context, client *http.Client, ref Ref, id int64) (string, repositoryMetadata, error) {
	if id <= 0 {
		return "", repositoryMetadata{}, ErrGiteeReviewPermission
	}
	endpoint, err := ref.repositoryURL()
	if err != nil {
		return "", repositoryMetadata{}, err
	}
	meta, err := readRepositoryMetadata(ctx, client, ref, endpoint)
	if err != nil {
		if hasHTTPStatus(err, http.StatusNotFound) {
			return "", repositoryMetadata{}, ErrGiteeReviewPermission
		}
		return "", repositoryMetadata{}, giteeReviewError(err)
	}
	if meta.ID != id || meta.DefaultBranch == "" {
		return "", repositoryMetadata{}, ErrGiteeReviewPermission
	}
	return endpoint, meta, nil
}

func giteeReviewTarget(ctx context.Context, client *http.Client, req ReviewRequest) (string, error) {
	if !GiteeTaskBranch(req.Head) || !GiteeReviewBase(req.Base) || req.Head == req.Base || !giteeGitSHA.MatchString(req.HeadSHA) {
		return "", ErrGiteeReviewPermission
	}
	endpoint, meta, err := giteeReviewRepository(ctx, client, req.Ref, req.GiteeRepoID)
	if err != nil {
		return "", err
	}
	if meta.DefaultBranch == req.Head {
		return "", ErrGiteeReviewPermission
	}
	return endpoint, nil
}

func VerifyGiteeReviewBranches(ctx context.Context, client *http.Client, req ReviewRequest) error {
	_, err := verifyGiteeReviewBranches(ctx, client, req, true)
	return err
}

// VerifyGiteeReviewSource 核对开放 PR 的当前源引用。目标分支可能已追到同一 SHA。
func VerifyGiteeReviewSource(ctx context.Context, client *http.Client, req ReviewRequest) error {
	_, err := verifyGiteeReviewBranches(ctx, client, req, false)
	return err
}

func verifyGiteeReviewBranches(ctx context.Context, client *http.Client, req ReviewRequest, creating bool) (string, error) {
	endpoint, err := giteeReviewTarget(ctx, client, req)
	if err != nil {
		return "", err
	}
	var base string
	if creating {
		base, err = giteeBranchCommit(ctx, client, req.Ref, endpoint+"/branches", req.Base)
		if err != nil {
			return "", giteeReviewError(err)
		}
	}
	head, err := giteeBranchCommit(ctx, client, req.Ref, endpoint+"/branches", req.Head)
	if err != nil {
		return "", giteeReviewError(err)
	}
	if !strings.EqualFold(head, req.HeadSHA) || strings.EqualFold(head, base) {
		return "", ErrGiteeReviewConflict
	}
	return endpoint, nil
}

func createGiteeReview(ctx context.Context, client *http.Client, req ReviewRequest) (Review, error) {
	if req.ClaimGiteeReview == nil {
		return Review{}, ErrGiteeReviewPermission
	}
	// Gitee 只接收分支名。发送前重新核对引用，发送后由交付入口以 PR 详情复核。
	endpoint, err := verifyGiteeReviewBranches(ctx, client, req, true)
	if err != nil {
		return Review{}, err
	}
	if err := req.ClaimGiteeReview(ctx); err != nil {
		return Review{}, err
	}
	resp, err := gitcred.GiteeCreatePullRequest(ctx, client, endpoint+"/pulls", req.Token, url.Values{
		"title": {req.Title}, "head": {req.Head}, "base": {req.Base}, "body": {req.Body},
		"close_related_issue": {"false"}, "prune_source_branch": {"false"},
	})
	if err != nil {
		return Review{}, ErrGiteeReviewUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return Review{}, ErrGiteeReviewCreateDenied
	}
	if resp.StatusCode != http.StatusCreated {
		return Review{}, fmt.Errorf("%w（HTTP %d）", ErrGiteeReviewUnknown, resp.StatusCode)
	}
	var created struct {
		Number int `json:"number"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, responseBodyLimit+1))
	if err != nil || len(raw) > responseBodyLimit || jsonUnmarshal(raw, &created) != nil || created.Number <= 0 {
		return Review{}, ErrGiteeReviewUnknown
	}
	// 创建响应只作为详情定位线索，不能作为评审证据。
	return Review{Number: strconv.Itoa(created.Number)}, nil
}

func getGiteeReview(ctx context.Context, client *http.Client, ref ReviewRef) (Review, error) {
	number, err := strconv.Atoi(ref.Number)
	if err != nil || number <= 0 || strconv.Itoa(number) != ref.Number {
		return Review{}, ErrGiteeReviewConflict
	}
	endpoint, _, err := giteeReviewRepository(ctx, client, ref.Ref, ref.GiteeRepoID)
	if err != nil {
		return Review{}, err
	}
	var row giteeReviewRow
	if err := ref.do(ctx, client, http.MethodGet, endpoint+"/pulls/"+ref.Number, nil, &row); err != nil {
		return Review{}, giteeReviewError(err)
	}
	return row.review(ref, number)
}

func (r giteeReviewRow) review(ref ReviewRef, number int) (Review, error) {
	url := "https://gitee.com/" + escapePath(ref.Repo) + "/pulls/" + strconv.Itoa(number)
	if r.Number != number || r.URL != url || r.Head.Repo.ID != ref.GiteeRepoID || r.Base.Repo.ID != ref.GiteeRepoID ||
		!strings.EqualFold(r.Head.Repo.Name, ref.Repo) || !strings.EqualFold(r.Base.Repo.Name, ref.Repo) ||
		!giteeGitSHA.MatchString(r.Head.SHA) || r.Head.Ref == "" || r.Base.Ref == "" {
		return Review{}, ErrGiteeReviewConflict
	}
	state := "unknown"
	mergeTime, mergeTimeErr := time.Parse(time.RFC3339, r.MergedAt)
	switch {
	case r.State == "merged" && mergeTimeErr == nil && !mergeTime.IsZero():
		state = "merged"
	case (r.State == "open" || r.State == "closed") && r.MergedAt == "":
		state = r.State
	}
	return Review{
		Number: ref.Number, URL: r.URL, Head: r.Head.Ref, Base: r.Base.Ref, HeadSHA: r.Head.SHA,
		MergeCommitSHA: r.MergeCommitSHA, State: state, Merged: state == "merged", MergeKnown: state != "unknown", Mergeable: r.Mergeable,
		description: r.Body, sameRepo: true,
	}, nil
}

func findGiteeReview(ctx context.Context, client *http.Client, req ReviewRequest, marker string) (*Review, error) {
	const maxPages, pageSize = 10, 20
	endpoint, err := giteeReviewTarget(ctx, client, req)
	if err != nil {
		return nil, err
	}
	owner, _, _ := strings.Cut(req.Repo, "/")
	query := url.Values{"state": {"all"}, "head": {owner + ":" + req.Head}, "base": {req.Base}, "per_page": {strconv.Itoa(pageSize)}}
	var found *Review
	checked := map[int]bool{}
	var blocked bool
	for page := 1; page <= maxPages; page++ {
		query.Set("page", strconv.Itoa(page))
		raw, headers, err := req.doRaw(ctx, client, http.MethodGet, endpoint+"/pulls?"+query.Encode(), nil)
		if err != nil {
			return nil, giteeReviewError(err)
		}
		var rows []giteeReviewRow
		if jsonUnmarshal(raw, &rows) != nil || rows == nil || len(rows) > pageSize {
			return nil, ErrGiteeReviewUnknown
		}
		for _, row := range rows {
			if row.Head.Ref != req.Head || row.Base.Ref != req.Base ||
				(row.Head.Repo.ID > 0 && row.Head.Repo.ID != req.GiteeRepoID) ||
				(row.Base.Repo.ID > 0 && row.Base.Repo.ID != req.GiteeRepoID) {
				continue
			}
			active := row.State != "closed" && row.State != "merged"
			if !hasDeliveryMarker(row.Body, marker) || row.Number <= 0 {
				blocked = blocked || active
				continue
			}
			if checked[row.Number] {
				continue
			}
			checked[row.Number] = true
			// 列表只定位候选，歧义由详情里的仓库、分支和源提交决定。
			rv, err := getGiteeReview(ctx, client, ReviewRef{Ref: req.Ref, Number: strconv.Itoa(row.Number), GiteeRepoID: req.GiteeRepoID})
			if errors.Is(err, ErrGiteeReviewConflict) {
				blocked = true
				continue
			}
			if err != nil {
				return nil, err
			}
			if !rv.MatchesDelivery(req.Head, req.Base, marker) || !strings.EqualFold(rv.HeadSHA, req.HeadSHA) {
				blocked = blocked || (rv.State != "closed" && rv.State != "merged")
				continue
			}
			if found != nil {
				return nil, ErrGiteeReviewConflict
			}
			found = &rv
		}
		total, _ := strconv.Atoi(headers.Get("total_page"))
		links := strings.Join(headers.Values("Link"), ",")
		if page < total || strings.Contains(links, "rel='next'") || strings.Contains(links, `rel="next"`) || (total == 0 && len(rows) == pageSize) {
			continue
		}
		if found == nil && blocked {
			return nil, ErrGiteeReviewConflict
		}
		return found, nil
	}
	return nil, ErrGiteeReviewUnknown
}
