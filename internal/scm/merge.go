package scm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// PR/MR 自动合并与分支清理原语（Phase 2A）。
//
// 职责边界：
//   - 统一封装 GitLab / GitHub / Gitee 三平台的合入与分支清理请求；
//   - 将可由上层 Merge Queue 通过 rebase 恢复的冲突/过期/不可合并态收敛为 ErrMergeConflict，
//     将已关闭未合并态区分为 ErrReviewNotMergeable，鉴权与网络故障保持普通错误返回；
//   - 已合并（含远端明确提示或回读评审状态确认为 merged）按幂等成功返回 AlreadyMerged=true；
//   - 删除分支时拒绝空名与 main/master 保护分支，三平台 404 均视为已清理幂等返回 nil。

var (
	// ErrMergeConflict 表示远端因冲突、分支过期、HEAD SHA 失配或暂不可合并拒绝合入，
	// 供上层 Merge Queue 识别并触发 rebase 后重试。
	ErrMergeConflict = errors.New("merge conflict")
	// ErrReviewNotMergeable 表示评审已处于关闭等终态且未合并，无法通过单纯 rebase 恢复。
	ErrReviewNotMergeable = errors.New("review not mergeable")

	// gitlabMergeRetryBackoffs 定义 GitLab MR 异步计算合并状态（checking/unchecked/preparing 等）
	// 导致 PUT /merge 返回 405/406/422 时的退避重试间隔；包级可变，方便单测缩短间隔秒跑。
	gitlabMergeRetryBackoffs = []time.Duration{
		1 * time.Second,
		1500 * time.Millisecond,
		2 * time.Second,
		2500 * time.Millisecond,
		3 * time.Second,
	}
)

// MergeReviewRequest 是一次 PR/MR 自动合并请求。
type MergeReviewRequest struct {
	Ref                ReviewRef
	Method             string // 默认 "squash"，支持 "merge" / "rebase"
	CommitTitle        string
	CommitMessage      string
	ExpectedHeadSHA    string
	RemoveSourceBranch bool
	AutoApproveGitee   bool // 针对 Gitee 自审门禁，开启时合并前自动调用 /review 与 /test（force=true）放行
}

// MergeResult 是一次 PR/MR 自动合并的归一化结果。
type MergeResult struct {
	Merged         bool
	MergeCommitSHA string
	AlreadyMerged  bool
	Detail         string
}

// MergeReview 合并一个已存在的 PR/MR，支持 GitLab / GitHub / Gitee 三平台。
func MergeReview(ctx context.Context, client *http.Client, req MergeReviewRequest) (MergeResult, error) {
	req.Ref.Provider = strings.ToLower(strings.TrimSpace(req.Ref.Provider))
	req.Ref.Repo = strings.TrimSpace(req.Ref.Repo)
	req.Ref.Number = strings.TrimSpace(req.Ref.Number)

	if req.Ref.Repo == "" {
		return MergeResult{}, errors.New("合并评审需要指定仓库")
	}
	if !isPositiveIntString(req.Ref.Number) {
		return MergeResult{}, fmt.Errorf("无效的评审编号 %q", req.Ref.Number)
	}
	method, err := normalizeMergeMethod(req.Method)
	if err != nil {
		return MergeResult{}, err
	}
	req.Method = method

	switch req.Ref.Provider {
	case "gitlab":
		return mergeGitLabReview(ctx, client, req)
	case "github":
		return mergeGitHubReview(ctx, client, req)
	case gitcred.GiteeProvider:
		return mergeGiteeReview(ctx, client, req)
	default:
		return MergeResult{}, fmt.Errorf("不支持的提供方 %q", req.Ref.Provider)
	}
}

func mergeGitLabReview(ctx context.Context, client *http.Client, req MergeReviewRequest) (MergeResult, error) {
	base, err := req.Ref.apiBase()
	if err != nil {
		return MergeResult{}, err
	}
	repo := strings.Trim(req.Ref.Repo, "/")
	number := req.Ref.Number
	u := base + "/projects/" + url.PathEscape(repo) + "/merge_requests/" + url.PathEscape(number) + "/merge"

	body := map[string]any{
		"squash": req.Method == "squash",
	}
	if msg := composeCommitMessage(req.CommitTitle, req.CommitMessage); msg != "" {
		if req.Method == "squash" {
			body["squash_commit_message"] = msg
		} else {
			body["merge_commit_message"] = msg
		}
	}
	if sha := strings.TrimSpace(req.ExpectedHeadSHA); sha != "" {
		body["sha"] = sha
	}
	if req.RemoveSourceBranch {
		body["should_remove_source_branch"] = true
	}

	mrURL := base + "/projects/" + url.PathEscape(repo) + "/merge_requests/" + url.PathEscape(number)
	maxAttempts := len(gitlabMergeRetryBackoffs) + 1
	for attempt := 0; attempt < maxAttempts; attempt++ {
		raw, _, err := req.Ref.doRaw(ctx, client, http.MethodPut, u, body)
		if err == nil {
			var out struct {
				State           string `json:"state"`
				MergeCommitSHA  string `json:"merge_commit_sha"`
				SquashCommitSHA string `json:"squash_commit_sha"`
				Message         string `json:"message"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				_ = jsonUnmarshal(raw, &out)
			}
			if strings.EqualFold(out.State, "closed") {
				return MergeResult{}, fmt.Errorf("%w: GitLab MR !%s 已关闭未合并", ErrReviewNotMergeable, number)
			}
			mergeSHA := firstNonEmpty(out.MergeCommitSHA, out.SquashCommitSHA)
			return MergeResult{
				Merged:         true,
				MergeCommitSHA: mergeSHA,
				Detail:         firstNonEmpty(strings.TrimSpace(out.Message), strings.TrimSpace(out.State)),
			}, nil
		}

		var statusErr *httpStatusError
		if !errors.As(err, &statusErr) || !isConflictStatus(statusErr.status, true) {
			return MergeResult{}, fmt.Errorf("合并 GitLab MR !%s：%w", number, err)
		}

		detail := extractHTTPStatusDetail(statusErr.message)
		if isAlreadyMergedDetail(detail) {
			return MergeResult{
				Merged:        true,
				AlreadyMerged: true,
				Detail:        detail,
			}, nil
		}

		// GitLab 返回 405/406/409/422 绝不盲目判为冲突：必须回读 MR 详情，
		// 精准区分已合并、已关闭、异步 checking 中（退避重试）、0-diff commits_status（关闭空 MR 并幂等收敛）与真实冲突（#IL2BP8）。
		var mr gitlabMRStatus
		if getErr := req.Ref.do(ctx, client, http.MethodGet, mrURL, nil, &mr); getErr == nil {
			state := strings.ToLower(strings.TrimSpace(mr.State))
			if state == "merged" {
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: firstNonEmpty(mr.MergeCommitSHA, mr.SquashCommitSHA),
					Detail:         firstNonEmpty(detail, "merge request already merged"),
				}, nil
			}
			if state == "closed" {
				return MergeResult{}, fmt.Errorf("%w: GitLab MR !%s 已关闭未合并：%w", ErrReviewNotMergeable, number, err)
			}

			detailed := strings.ToLower(strings.TrimSpace(mr.DetailedMergeStatus))
			mergeSt := strings.ToLower(strings.TrimSpace(mr.MergeStatus))
			baseSHA := strings.TrimSpace(mr.DiffRefs.BaseSHA)
			headSHA := strings.TrimSpace(mr.DiffRefs.HeadSHA)

			// 0 commits 差异（commits_status 或 base_sha == head_sha）：分支变更已全部在目标分支中，关闭空 MR 并幂等收敛。
			if detailed == "commits_status" || (baseSHA != "" && headSHA != "" && strings.EqualFold(baseSHA, headSHA)) {
				_ = CloseReview(ctx, client, req.Ref)
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: firstNonEmpty(headSHA, mr.SHA, baseSHA),
					Detail:         "分支变更已全部包含在目标分支中（0 diff），已自动收敛",
				}, nil
			}

			// GitLab 异步计算可合并状态（checking/unchecked/preparing/approvals_syncing 等），或刚算完转为 mergeable：退避重试。
			if statusErr.status != http.StatusConflict && isGitLabMergeCheckingOrReady(detailed, mergeSt, mr.HasConflicts) {
				if attempt < len(gitlabMergeRetryBackoffs) {
					if sleepErr := sleepWithContext(ctx, gitlabMergeRetryBackoffs[attempt]); sleepErr != nil {
						return MergeResult{}, fmt.Errorf("等待 GitLab MR !%s 合并状态检查被中断：%w", number, sleepErr)
					}
					continue
				}
				return MergeResult{}, fmt.Errorf("合并 GitLab MR !%s 失败（GitLab 合并检查超时，detailed_merge_status=%s, merge_status=%s）：%w",
					number, firstNonEmpty(detailed, "-"), firstNonEmpty(mergeSt, "-"), err)
			}

			// 仅当明确存在冲突、409 SHA 失配、或老版本/精简接口未返回任何细分状态时归类为 ErrMergeConflict。
			if mr.HasConflicts || detailed == "conflict" || (mergeSt == "cannot_be_merged" && detailed != "commits_status") ||
				statusErr.status == http.StatusConflict || (detailed == "" && mergeSt == "") {
				return MergeResult{}, fmt.Errorf("%w: GitLab MR !%s：%w", ErrMergeConflict, number, err)
			}

			return MergeResult{}, fmt.Errorf("合并 GitLab MR !%s 被拒绝（detailed_merge_status=%s, merge_status=%s）：%w",
				number, firstNonEmpty(detailed, "-"), firstNonEmpty(mergeSt, "-"), err)
		}

		// 回读 MR 详情失败时保守归类为 ErrMergeConflict，供上层 Merge Queue 尝试 rebase 恢复。
		return MergeResult{}, fmt.Errorf("%w: GitLab MR !%s：%w", ErrMergeConflict, number, err)
	}
	return MergeResult{}, fmt.Errorf("合并 GitLab MR !%s 超出最大重试次数", number)
}

type gitlabMRStatus struct {
	State               string `json:"state"`
	MergeStatus         string `json:"merge_status"`
	DetailedMergeStatus string `json:"detailed_merge_status"`
	HasConflicts        bool   `json:"has_conflicts"`
	SHA                 string `json:"sha"`
	MergeCommitSHA      string `json:"merge_commit_sha"`
	SquashCommitSHA     string `json:"squash_commit_sha"`
	DiffRefs            struct {
		BaseSHA string `json:"base_sha"`
		HeadSHA string `json:"head_sha"`
	} `json:"diff_refs"`
}

func isGitLabMergeCheckingOrReady(detailed, mergeStatus string, hasConflicts bool) bool {
	if hasConflicts || detailed == "commits_status" {
		return false
	}
	switch detailed {
	case "checking", "unchecked", "preparing", "approvals_syncing", "mergeable":
		return true
	}
	switch mergeStatus {
	case "checking", "unchecked", "cannot_be_merged_recheck", "can_be_merged":
		return true
	}
	return false
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// CloseReview 幂等关闭一个已存在的 PR/MR（主要用于清理 0-diff 空 PR/MR），支持 GitLab / GitHub / Gitee 三平台。
func CloseReview(ctx context.Context, client *http.Client, ref ReviewRef) error {
	ref.Provider = strings.ToLower(strings.TrimSpace(ref.Provider))
	ref.Repo = strings.TrimSpace(ref.Repo)
	ref.Number = strings.TrimSpace(ref.Number)

	if ref.Repo == "" {
		return errors.New("关闭评审需要指定仓库")
	}
	if !isPositiveIntString(ref.Number) {
		return fmt.Errorf("无效的评审编号 %q", ref.Number)
	}

	switch ref.Provider {
	case "gitlab":
		base, err := ref.apiBase()
		if err != nil {
			return err
		}
		repo := strings.Trim(ref.Repo, "/")
		u := base + "/projects/" + url.PathEscape(repo) + "/merge_requests/" + url.PathEscape(ref.Number)
		if _, _, err := ref.doRaw(ctx, client, http.MethodPut, u, map[string]any{"state_event": "close"}); err != nil {
			if isNotFound(err) {
				return nil
			}
			return fmt.Errorf("关闭 GitLab MR !%s：%w", ref.Number, err)
		}
		return nil

	case "github":
		base, err := ref.apiBase()
		if err != nil {
			return err
		}
		repo := strings.Trim(ref.Repo, "/")
		u := base + "/repos/" + repo + "/pulls/" + url.PathEscape(ref.Number)
		if _, _, err := ref.doRaw(ctx, client, http.MethodPatch, u, map[string]any{"state": "closed"}); err != nil {
			if isNotFound(err) {
				return nil
			}
			return fmt.Errorf("关闭 GitHub PR #%s：%w", ref.Number, err)
		}
		return nil

	case gitcred.GiteeProvider:
		repoURL, err := ref.repositoryURL()
		if err != nil {
			return err
		}
		if strings.TrimSpace(ref.Token) == "" {
			return errors.New("Gitee 凭据为空")
		}
		u := repoURL + "/pulls/" + ref.Number
		status, raw, err := giteeDo(ctx, client, ref.Ref, http.MethodPatch, u, map[string]any{"state": "closed"})
		if err != nil {
			return fmt.Errorf("关闭 Gitee PR #%s：%w", ref.Number, err)
		}
		if (status >= 200 && status < 300) || status == http.StatusNotFound {
			return nil
		}
		detail := extractJSONMessage(raw, ref.Token)
		return &httpStatusError{
			status:  status,
			message: formatGiteeStatusError("关闭 Gitee PR", ref.Number, status, detail),
		}

	default:
		return fmt.Errorf("不支持的提供方 %q", ref.Provider)
	}
}

func mergeGitHubReview(ctx context.Context, client *http.Client, req MergeReviewRequest) (MergeResult, error) {
	base, err := req.Ref.apiBase()
	if err != nil {
		return MergeResult{}, err
	}
	repo := strings.Trim(req.Ref.Repo, "/")
	number := req.Ref.Number
	u := base + "/repos/" + repo + "/pulls/" + url.PathEscape(number) + "/merge"

	body := map[string]any{
		"merge_method": req.Method,
	}
	if title := strings.TrimSpace(req.CommitTitle); title != "" {
		body["commit_title"] = title
	}
	if msg := strings.TrimSpace(req.CommitMessage); msg != "" {
		body["commit_message"] = msg
	}
	if sha := strings.TrimSpace(req.ExpectedHeadSHA); sha != "" {
		body["sha"] = sha
	}

	raw, _, err := req.Ref.doRaw(ctx, client, http.MethodPut, u, body)
	if err == nil {
		var out struct {
			SHA     string `json:"sha"`
			Merged  *bool  `json:"merged"`
			Message string `json:"message"`
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			_ = jsonUnmarshal(raw, &out)
		}
		if out.Merged != nil && !*out.Merged {
			if isAlreadyMergedDetail(out.Message) {
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: out.SHA,
					Detail:         strings.TrimSpace(out.Message),
				}, nil
			}
			return MergeResult{}, fmt.Errorf("%w: GitHub PR #%s 未合并：%s", ErrMergeConflict, number, strings.TrimSpace(out.Message))
		}
		return MergeResult{
			Merged:         true,
			MergeCommitSHA: out.SHA,
			Detail:         strings.TrimSpace(out.Message),
		}, nil
	}

	var statusErr *httpStatusError
	if errors.As(err, &statusErr) && isConflictStatus(statusErr.status, false) {
		detail := extractHTTPStatusDetail(statusErr.message)
		if isAlreadyMergedDetail(detail) {
			return MergeResult{
				Merged:        true,
				AlreadyMerged: true,
				Detail:        detail,
			}, nil
		}
		if rv, getErr := GetReview(ctx, client, req.Ref); getErr == nil {
			if rv.Merged {
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: rv.MergeCommitSHA,
					Detail:         firstNonEmpty(detail, "pull request already merged"),
				}, nil
			}
			if rv.State == "closed" {
				return MergeResult{}, fmt.Errorf("%w: GitHub PR #%s 已关闭未合并：%w", ErrReviewNotMergeable, number, err)
			}
		}
		return MergeResult{}, fmt.Errorf("%w: GitHub PR #%s：%w", ErrMergeConflict, number, err)
	}
	if errors.As(err, &statusErr) && statusErr.status == http.StatusUnprocessableEntity {
		detail := extractHTTPStatusDetail(statusErr.message)
		if isAlreadyMergedDetail(detail) {
			return MergeResult{
				Merged:        true,
				AlreadyMerged: true,
				Detail:        detail,
			}, nil
		}
		if rv, getErr := GetReview(ctx, client, req.Ref); getErr == nil {
			if rv.Merged {
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: rv.MergeCommitSHA,
					Detail:         firstNonEmpty(detail, "pull request already merged"),
				}, nil
			}
			if rv.State == "closed" {
				return MergeResult{}, fmt.Errorf("%w: GitHub PR #%s 已关闭未合并：%w", ErrReviewNotMergeable, number, err)
			}
		}
	}
	return MergeResult{}, fmt.Errorf("合并 GitHub PR #%s：%w", number, err)
}

func mergeGiteeReview(ctx context.Context, client *http.Client, req MergeReviewRequest) (MergeResult, error) {
	repoURL, err := req.Ref.repositoryURL()
	if err != nil {
		return MergeResult{}, err
	}
	if strings.TrimSpace(req.Ref.Token) == "" {
		return MergeResult{}, errors.New("Gitee 凭据为空")
	}
	number := req.Ref.Number
	prURL := repoURL + "/pulls/" + number

	// Gitee 仓库启用审查/测试门禁时，合并前按需尝试强制放行。
	// 若仓库未开启对应门禁或已放行，平台可能返回 4xx；除 401 鉴权失败与网络错误外不中断，
	// 交由随后的 PUT /merge 给出权威合入结论。
	if req.AutoApproveGitee {
		for _, gate := range []string{"review", "test"} {
			status, raw, err := giteeDo(ctx, client, req.Ref.Ref, http.MethodPost, prURL+"/"+gate, map[string]any{"force": true})
			if err != nil {
				return MergeResult{}, fmt.Errorf("Gitee PR #%s 自动放行(%s)失败：%w", number, gate, err)
			}
			if status == http.StatusUnauthorized {
				detail := extractJSONMessage(raw, req.Ref.Token)
				return MergeResult{}, &httpStatusError{
					status:  status,
					message: formatGiteeStatusError("Gitee PR 自动放行("+gate+")", number, status, detail),
				}
			}
		}
	}

	body := map[string]any{
		"merge_method": req.Method,
	}
	if title := strings.TrimSpace(req.CommitTitle); title != "" {
		body["title"] = title
	}
	if msg := strings.TrimSpace(req.CommitMessage); msg != "" {
		body["description"] = msg
	}
	if req.RemoveSourceBranch {
		body["prune_source_branch"] = true
	}

	status, raw, err := giteeDo(ctx, client, req.Ref.Ref, http.MethodPut, prURL+"/merge", body)
	if err != nil {
		return MergeResult{}, fmt.Errorf("合并 Gitee PR #%s：%w", number, err)
	}
	if status >= 200 && status < 300 {
		var out struct {
			SHA            string `json:"sha"`
			MergeCommitSHA string `json:"merge_commit_sha"`
			Merged         *bool  `json:"merged"`
			Message        string `json:"message"`
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			_ = jsonUnmarshal(raw, &out)
		}
		detail := sanitizeSecret(strings.TrimSpace(out.Message), req.Ref.Token)
		mergeSHA := firstNonEmpty(out.SHA, out.MergeCommitSHA)
		if out.Merged != nil && !*out.Merged {
			if isAlreadyMergedDetail(detail) {
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: mergeSHA,
					Detail:         detail,
				}, nil
			}
			return MergeResult{}, fmt.Errorf("%w: Gitee PR #%s 未合并：%s", ErrMergeConflict, number, detail)
		}
		return MergeResult{
			Merged:         true,
			MergeCommitSHA: mergeSHA,
			Detail:         detail,
		}, nil
	}

	detail := extractJSONMessage(raw, req.Ref.Token)
	httpErr := &httpStatusError{
		status:  status,
		message: formatGiteeStatusError("合并 Gitee PR", number, status, detail),
	}
	if isConflictStatus(status, true) {
		if isAlreadyMergedDetail(detail) {
			return MergeResult{
				Merged:        true,
				AlreadyMerged: true,
				Detail:        detail,
			}, nil
		}
		if rv, ok := readGiteeReviewState(ctx, client, req.Ref, repoURL); ok {
			if rv.Merged {
				return MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: rv.MergeCommitSHA,
					Detail:         firstNonEmpty(detail, "pull request already merged"),
				}, nil
			}
			if rv.State == "closed" {
				return MergeResult{}, fmt.Errorf("%w: %w", ErrReviewNotMergeable, httpErr)
			}
		}
		return MergeResult{}, fmt.Errorf("%w: %w", ErrMergeConflict, httpErr)
	}
	if status == http.StatusBadRequest && isAlreadyMergedDetail(detail) {
		return MergeResult{
			Merged:        true,
			AlreadyMerged: true,
			Detail:        detail,
		}, nil
	}
	return MergeResult{}, httpErr
}

// readGiteeReviewState 在合入收到冲突状态时回读 Gitee PR 状态，用于区分「已合并幂等」「已关闭不可合并」与「真实冲突」。
// 调用方提供了 GiteeRepoID 时复用严格校验的 GetReview；未提供时走官方只读端点轻量回读状态字段。
func readGiteeReviewState(ctx context.Context, client *http.Client, ref ReviewRef, repoURL string) (Review, bool) {
	if ref.GiteeRepoID > 0 {
		rv, err := GetReview(ctx, client, ref)
		if err != nil {
			return Review{}, false
		}
		return rv, true
	}
	var row giteeReviewRow
	if err := ref.do(ctx, client, http.MethodGet, repoURL+"/pulls/"+ref.Number, nil, &row); err != nil {
		return Review{}, false
	}
	merged := strings.EqualFold(strings.TrimSpace(row.State), "merged") || strings.TrimSpace(row.MergedAt) != ""
	state := normalizeState(row.State, merged)
	return Review{
		Number:         ref.Number,
		State:          state,
		Merged:         merged,
		MergeKnown:     state != "unknown",
		MergeCommitSHA: row.MergeCommitSHA,
	}, true
}

// DeleteBranch 在远端仓库幂等删除指定分支（三平台 404 均视为已清理返回 nil）。
// 明确拒绝空分支名及 main/master 保护分支，避免合入后误删主干。
func DeleteBranch(ctx context.Context, client *http.Client, ref Ref, branch string) error {
	ref.Provider = strings.ToLower(strings.TrimSpace(ref.Provider))
	ref.Repo = strings.TrimSpace(ref.Repo)
	branch = strings.TrimSpace(branch)

	if branch == "" {
		return errors.New("删除分支需要指定分支名")
	}
	if isProtectedBranchName(branch) {
		return fmt.Errorf("禁止删除保护分支 %q", branch)
	}
	if strings.Contains(branch, "..") || strings.Contains(branch, "\\") ||
		strings.ContainsFunc(branch, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("无效的分支名 %q", branch)
	}
	if ref.Repo == "" {
		return errors.New("删除分支需要指定仓库")
	}

	switch ref.Provider {
	case "gitlab":
		base, err := ref.apiBase()
		if err != nil {
			return err
		}
		repo := strings.Trim(ref.Repo, "/")
		u := base + "/projects/" + url.PathEscape(repo) + "/repository/branches/" + url.PathEscape(branch)
		if _, _, err := ref.doRaw(ctx, client, http.MethodDelete, u, nil); err != nil {
			if isNotFound(err) {
				return nil
			}
			return fmt.Errorf("删除 GitLab 分支 %s：%w", branch, err)
		}
		return nil

	case "github":
		base, err := ref.apiBase()
		if err != nil {
			return err
		}
		repo := strings.Trim(ref.Repo, "/")
		// GitHub Git Refs API 要求保留分支名中的斜杠分段（如 heads/feat/story-1），仅对段内特殊字符编码。
		u := base + "/repos/" + repo + "/git/refs/heads/" + escapePath(branch)
		if _, _, err := ref.doRaw(ctx, client, http.MethodDelete, u, nil); err != nil {
			if isNotFound(err) {
				return nil
			}
			// GitHub 对已不存在的引用有时返回 422 "Reference does not exist"，同样按幂等已删处理。
			if hasHTTPStatus(err, http.StatusUnprocessableEntity) &&
				strings.Contains(strings.ToLower(err.Error()), "reference does not exist") {
				return nil
			}
			return fmt.Errorf("删除 GitHub 分支 %s：%w", branch, err)
		}
		return nil

	case gitcred.GiteeProvider:
		repoURL, err := ref.repositoryURL()
		if err != nil {
			return err
		}
		if strings.TrimSpace(ref.Token) == "" {
			return errors.New("Gitee 凭据为空")
		}
		u := repoURL + "/branches/" + url.PathEscape(branch)
		status, raw, err := giteeDo(ctx, client, ref, http.MethodDelete, u, nil)
		if err != nil {
			return fmt.Errorf("删除 Gitee 分支 %s：%w", branch, err)
		}
		if (status >= 200 && status < 300) || status == http.StatusNotFound {
			return nil
		}
		detail := extractJSONMessage(raw, ref.Token)
		return &httpStatusError{
			status:  status,
			message: formatGiteeStatusError("删除 Gitee 分支 "+branch, "", status, detail),
		}

	default:
		return fmt.Errorf("不支持的提供方 %q", ref.Provider)
	}
}

// giteeDo 向 Gitee 官方 API 发送写请求（PUT/POST/DELETE），遵循与 internal/gitcred 相同的安全边界：
// 仅允许 https://gitee.com/api/v5/repos/...，凭据仅放 Authorization Bearer 头，不跟随重定向，且错误与摘要不泄露令牌。
func giteeDo(ctx context.Context, client *http.Client, ref Ref, method, endpoint string, body any) (int, []byte, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host != "gitee.com" || u.User != nil || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/api/v5/repos/") || u.Query().Has("access_token") {
		return 0, nil, errors.New("Gitee 请求地址无效")
	}
	token := strings.TrimSpace(ref.Token)
	if token == "" {
		return 0, nil, errors.New("Gitee 凭据为空")
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return 0, nil, errors.New("Gitee 请求无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		// 写操作无平台幂等键，禁止底层连接复用失败时自动重放请求体。
		req.GetBody = nil
	}

	locked := http.Client{Timeout: 30 * time.Second}
	if client != nil {
		locked.Transport = client.Transport
		if client.Timeout > 0 {
			locked.Timeout = client.Timeout
		}
	}
	locked.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := locked.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, errors.New("Gitee 请求失败，请检查网络或凭据")
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, responseBodyLimit))
	if err != nil {
		return resp.StatusCode, nil, errors.New("Gitee 响应读取失败")
	}
	return resp.StatusCode, raw, nil
}

func normalizeMergeMethod(method string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "", "squash":
		return "squash", nil
	case "merge":
		return "merge", nil
	case "rebase":
		return "rebase", nil
	default:
		return "", fmt.Errorf("不支持的合并方式 %q（仅支持 squash/merge/rebase）", method)
	}
}

func isPositiveIntString(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0 && strconv.Itoa(n) == s
}

func isProtectedBranchName(branch string) bool {
	trimmed := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/"))
	return trimmed == "main" || trimmed == "master"
}

func composeCommitMessage(title, body string) string {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	switch {
	case title != "" && body != "":
		return title + "\n\n" + body
	case title != "":
		return title
	default:
		return body
	}
}

// isConflictStatus 区分各平台表示合并冲突或当前不可合并的 HTTP 状态码：
// GitLab 与 Gitee 使用 405/406/409/422；GitHub 使用 405/409。
func isConflictStatus(status int, include406And422 bool) bool {
	switch status {
	case http.StatusMethodNotAllowed, http.StatusConflict:
		return true
	case http.StatusNotAcceptable, http.StatusUnprocessableEntity:
		return include406And422
	default:
		return false
	}
}

func isAlreadyMergedDetail(detail string) bool {
	lower := strings.ToLower(detail)
	return strings.Contains(lower, "already merged") ||
		strings.Contains(lower, "already been merged") ||
		strings.Contains(detail, "已经合并") ||
		strings.Contains(detail, "已合并")
}

func extractHTTPStatusDetail(msg string) string {
	if _, after, ok := strings.Cut(msg, "HTTP "); ok {
		if _, body, ok := strings.Cut(after, " "); ok {
			body = strings.TrimSpace(body)
			if parsed := extractJSONMessage([]byte(body), ""); parsed != "" {
				return parsed
			}
			return body
		}
	}
	return strings.TrimSpace(msg)
}

func extractJSONMessage(raw []byte, secret string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var payload map[string]any
	if json.Unmarshal(trimmed, &payload) == nil {
		for _, key := range []string{"message", "error"} {
			if val, ok := payload[key]; ok {
				switch v := val.(type) {
				case string:
					if s := strings.TrimSpace(v); s != "" {
						return sanitizeSecret(s, secret)
					}
				case []any:
					parts := make([]string, 0, len(v))
					for _, item := range v {
						if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
							parts = append(parts, strings.TrimSpace(s))
						}
					}
					if len(parts) > 0 {
						return sanitizeSecret(strings.Join(parts, "; "), secret)
					}
				}
			}
		}
	}
	s := string(trimmed)
	if len(s) > 512 {
		s = s[:512]
	}
	return sanitizeSecret(s, secret)
}

func sanitizeSecret(s, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED]")
}

func formatGiteeStatusError(action, number string, status int, detail string) string {
	prefix := action
	if number != "" {
		prefix += " #" + number
	}
	if detail != "" {
		return fmt.Sprintf("%s失败（HTTP %d %s）", prefix, status, detail)
	}
	return fmt.Sprintf("%s失败（HTTP %d）", prefix, status)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
