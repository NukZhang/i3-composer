package scm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// 交付评审（005）：一次交付推成一个 PR/MR，之后读回评审与合并状态。
//
// 归一化的 Review 带 open / merged / closed，缺少证据时为 unknown。
// 「closed 但 merged=false」就是「评审未通过」，这一层不替它下结论——那是页面的措辞；
// 这里只如实给出两个字段（状态与是否合并），让上层能分开表达「关了」与「合了」。

// ReviewRequest 是一次开评审需要的全部输入。
type ReviewRequest struct {
	Ref
	Head             string // 源分支
	Base             string // 目标分支
	Title            string
	Body             string
	GiteeRepoID      int64
	HeadSHA          string
	ClaimGiteeReview func(context.Context) error
}

// ReviewRef 定位一个已存在的评审。
type ReviewRef struct {
	Ref
	Number      string
	GiteeRepoID int64
}

// Review 是归一化后的评审状态。
type Review struct {
	Number         string
	URL            string
	State          string // open | merged | closed
	Merged         bool
	MergeKnown     bool
	Head           string
	Base           string
	HeadSHA        string
	MergeCommitSHA string
	Mergeable      *bool
	description    string
	sameRepo       bool
}

// MatchesDelivery 核对远端本身的源仓库、目标仓库、分支和交付标识。
func (r Review) MatchesDelivery(head, base, marker string) bool {
	return r.sameRepo && r.Head == head && r.Base == base && hasDeliveryMarker(r.description, marker)
}

func hasDeliveryMarker(description, marker string) bool {
	// 平台可能规范化换行，标识仍须是正文中独立的一行。
	description = strings.ReplaceAll(description, "\r\n", "\n")
	return strings.Contains("\n"+description+"\n", "\n"+marker+"\n")
}

// CreateReview 开一个 PR/MR。Gitee 只返回待详情回读的编号。
//
// 失败必须带平台原文：分支保护、已存在相同评审、无权限都是「人要去仓库里解决的问题」，
// 抹成一句「发起失败」等于让人猜（FR-015）。
func CreateReview(ctx context.Context, client *http.Client, req ReviewRequest) (Review, error) {
	if req.Provider == gitcred.GiteeProvider {
		if req.GiteeRepoID == 0 {
			return Review{}, gitcred.ErrGiteeReadOnly
		}
		return createGiteeReview(ctx, client, req)
	}
	base, err := req.apiBase()
	if err != nil {
		return Review{}, err
	}
	switch req.Provider {
	case "github":
		var out struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
			State   string `json:"state"`
		}
		u := base + "/repos/" + strings.Trim(req.Repo, "/") + "/pulls"
		if err := req.do(ctx, client, http.MethodPost, u, map[string]any{
			"title": req.Title, "head": req.Head, "base": req.Base, "body": req.Body,
		}, &out); err != nil {
			return Review{}, fmt.Errorf("发起评审：%w", err)
		}
		return Review{Number: fmt.Sprint(out.Number), URL: out.HTMLURL,
			State: normalizeState(out.State, false), Head: req.Head, Base: req.Base}, nil
	case "gitlab":
		var out struct {
			IID    int    `json:"iid"`
			WebURL string `json:"web_url"`
			State  string `json:"state"`
		}
		u := base + "/projects/" + url.PathEscape(req.Repo) + "/merge_requests"
		if err := req.do(ctx, client, http.MethodPost, u, map[string]any{
			"source_branch": req.Head, "target_branch": req.Base,
			"title": req.Title, "description": req.Body,
		}, &out); err != nil {
			return Review{}, fmt.Errorf("发起评审：%w", err)
		}
		return Review{Number: fmt.Sprint(out.IID), URL: normalizeReviewURL(out.WebURL, req.BaseURL),
			State: normalizeState(out.State, false), Head: req.Head, Base: req.Base}, nil
	}
	return Review{}, fmt.Errorf("不支持的提供方 %q", req.Provider)
}

// FindDeliveryReview 处理重复发起和远端已接单但响应丢失。只认同仓库、同一对分支和同一交付标识。
func FindDeliveryReview(ctx context.Context, client *http.Client, req ReviewRequest, marker string) (*Review, error) {
	if req.Provider == gitcred.GiteeProvider {
		if req.GiteeRepoID == 0 {
			return nil, gitcred.ErrGiteeReadOnly
		}
		return findGiteeReview(ctx, client, req, marker)
	}
	base, err := req.apiBase()
	if err != nil {
		return nil, err
	}
	repo := strings.Trim(req.Repo, "/")
	query := url.Values{"state": {"all"}, "per_page": {"20"}}
	var endpoint string
	switch req.Provider {
	case "github":
		endpoint = base + "/repos/" + repo + "/pulls"
		query.Set("head", strings.SplitN(repo, "/", 2)[0]+":"+req.Head)
		query.Set("base", req.Base)
	case "gitlab":
		endpoint = base + "/projects/" + url.PathEscape(repo) + "/merge_requests"
		query.Set("scope", "all")
		query.Set("source_branch", req.Head)
		query.Set("target_branch", req.Base)
	}
	var found *Review
	var unknown bool
	for page := 1; page <= 10; page++ {
		query.Set("page", strconv.Itoa(page))
		raw, headers, err := req.doRaw(ctx, client, http.MethodGet, endpoint+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var rows []deliveryReviewRow
		if err := jsonUnmarshal(raw, &rows); err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, fmt.Errorf("平台未返回可核对的评审列表")
		}
		for _, row := range rows {
			review, description, known, sameRepo := row.asDelivery(req.Provider, repo)
			if req.Provider == "gitlab" {
				review.URL = normalizeReviewURL(review.URL, req.BaseURL)
			}
			if review.Head != req.Head || review.Base != req.Base || (known && !sameRepo) {
				continue
			}
			if !known || !hasDeliveryMarker(description, marker) ||
				review.Number == "0" || review.URL == "" || review.State == "unknown" {
				unknown = true
				continue
			}
			if found != nil && found.Number != review.Number {
				return nil, fmt.Errorf("平台返回了多个该交付的评审，需在仓库核对")
			}
			found = &review
		}
		if headers.Get("X-Next-Page") == "" && !strings.Contains(strings.Join(headers.Values("Link"), ","), `; rel="next"`) {
			if found == nil && unknown {
				return nil, fmt.Errorf("分支 %s → %s 已有评审，但缺少可核对的交付证据，请先在仓库确认", req.Head, req.Base)
			}
			return found, nil
		}
	}
	return nil, fmt.Errorf("评审列表超出核对上限")
}

type reviewBranch struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		ID   int64  `json:"id"`
		Name string `json:"full_name"`
	} `json:"repo"`
}

type deliveryReviewRow struct {
	Number          int          `json:"number"`
	IID             int          `json:"iid"`
	HTMLURL         string       `json:"html_url"`
	WebURL          string       `json:"web_url"`
	Body            string       `json:"body"`
	Description     string       `json:"description"`
	State           string       `json:"state"`
	Merged          *bool        `json:"merged"`
	MergedAt        string       `json:"merged_at"`
	Head            reviewBranch `json:"head"`
	Base            reviewBranch `json:"base"`
	SourceBranch    string       `json:"source_branch"`
	TargetBranch    string       `json:"target_branch"`
	SourceProject   int          `json:"source_project_id"`
	TargetProject   int          `json:"target_project_id"`
	ProjectID       int          `json:"project_id"`
	SHA             string       `json:"sha"`
	MergeCommitSHA      string `json:"merge_commit_sha"`
	SquashCommitSHA     string `json:"squash_commit_sha"`
	Mergeable           *bool  `json:"mergeable"`
	MergeStatus         string `json:"merge_status"`
	DetailedMergeStatus string `json:"detailed_merge_status"`
	HasConflicts        bool   `json:"has_conflicts"`
	DiffRefs            struct {
		BaseSHA string `json:"base_sha"`
		HeadSHA string `json:"head_sha"`
	} `json:"diff_refs"`
}

func (r deliveryReviewRow) asDelivery(provider, repo string) (review Review, description string, known, sameRepo bool) {
	merged := r.MergedAt != "" || r.State == "merged"
	review = Review{State: normalizeState(r.State, merged), Merged: merged}
	if provider == "github" {
		review.Number, review.URL = strconv.Itoa(r.Number), r.HTMLURL
		review.Head, review.Base = r.Head.Ref, r.Base.Ref
		return review, r.Body, r.Head.Repo.Name != "" && r.Base.Repo.Name != "",
			strings.EqualFold(r.Head.Repo.Name, repo) && strings.EqualFold(r.Base.Repo.Name, repo)
	}
	review.Number, review.URL = strconv.Itoa(r.IID), r.WebURL
	review.Head, review.Base = r.SourceBranch, r.TargetBranch
	return review, r.Description, r.SourceProject > 0 && r.TargetProject > 0, r.SourceProject == r.TargetProject
}

// GetReview 读回评审状态。
func GetReview(ctx context.Context, client *http.Client, ref ReviewRef) (Review, error) {
	if ref.Provider == gitcred.GiteeProvider {
		if ref.GiteeRepoID == 0 {
			return Review{}, gitcred.ErrGiteeReadOnly
		}
		return getGiteeReview(ctx, client, ref)
	}
	base, err := ref.apiBase()
	if err != nil {
		return Review{}, err
	}
	repo := strings.Trim(ref.Repo, "/")
	var endpoint string
	switch ref.Provider {
	case "github":
		endpoint = base + "/repos/" + repo + "/pulls/"
	case "gitlab":
		endpoint = base + "/projects/" + url.PathEscape(repo) + "/merge_requests/"
	}
	var out deliveryReviewRow
	if err := ref.do(ctx, client, http.MethodGet, endpoint+url.PathEscape(ref.Number), nil, &out); err != nil {
		return Review{}, fmt.Errorf("读取评审 %s：%w", ref.Number, err)
	}
	review, description, known, sameRepo := out.asDelivery(ref.Provider, repo)
	if ref.Provider == "gitlab" {
		review.URL = normalizeReviewURL(review.URL, ref.BaseURL)
	}
	review.description, review.sameRepo = description, known && sameRepo
	if ref.Provider == "github" {
		// 单条 PR 读回以 merged 字段为准，缺字段时生产门禁仍需判不了。
		review.MergeKnown = out.Merged != nil
		review.Merged = review.MergeKnown && *out.Merged
		review.State = normalizeState(out.State, review.Merged)
		review.HeadSHA = out.Head.SHA
		review.MergeCommitSHA = out.MergeCommitSHA
		review.Mergeable = out.Mergeable
		return review, nil
	}
	// GitLab 的 state 是合并结论，diff_refs 绑定评审使用的源提交。
	review.Merged = strings.EqualFold(out.State, "merged")
	review.State = normalizeState(out.State, review.Merged)
	review.MergeKnown = review.State != "unknown"
	review.MergeCommitSHA = firstNonEmpty(out.MergeCommitSHA, out.SquashCommitSHA)
	review.sameRepo = review.sameRepo && out.ProjectID == out.TargetProject
	if id, err := strconv.Atoi(repo); err == nil {
		review.sameRepo = review.sameRepo && out.TargetProject == id
	}
	review.HeadSHA = out.SHA
	if sha := out.DiffRefs.HeadSHA; sha != "" {
		if out.SHA == "" || strings.EqualFold(out.SHA, sha) {
			review.HeadSHA = sha
		} else {
			review.HeadSHA = ""
		}
	}
	return review, nil
}

// normalizeState 把两家的状态词收成三态。
//
// 合并优先于关闭：GitHub 上 state=closed 且 merged=true 是常见组合（合并即关闭），
// 事实是「合了」，不能因为状态词叫 closed 就读成「评审未通过」（FR-014 的反面）。
func normalizeState(state string, merged bool) string {
	if merged {
		return "merged"
	}
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "open", "opened", "reopened":
		return "open"
	case "closed":
		return "closed"
	case "merged":
		return "merged"
	}
	return "unknown"
}

// NormalizeReviewURL 是 normalizeReviewURL 的导出入口，供上层（如 Merge Queue 重试旧记录）重写内网假域名。
func NormalizeReviewURL(rawURL, baseURL string) string {
	return normalizeReviewURL(rawURL, baseURL)
}

// normalizeReviewURL 将自建 GitLab 返回的内网/容器假域名 web_url（如 http://gitlab.test:8929/...）
// 按配置的外部可达 baseURL（如 http://49.233.223.86:8929）重写 scheme 与 host:port，保留 path/query/fragment；
// 对 github.com / gitee.com / gitlab.com 等公网域名保持原样（#IL2BP8）。
func normalizeReviewURL(rawURL, baseURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	baseURL = strings.TrimSpace(baseURL)
	if rawURL == "" || baseURL == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return rawURL
	}
	b, err := url.Parse(baseURL)
	if err != nil || (b.Scheme != "http" && b.Scheme != "https") || b.Host == "" {
		return rawURL
	}
	if isPublicSCMHost(u.Hostname()) || isPublicSCMHost(b.Hostname()) {
		return rawURL
	}
	if strings.EqualFold(u.Scheme, b.Scheme) && strings.EqualFold(u.Host, b.Host) {
		return rawURL
	}
	rewritten := *u
	rewritten.Scheme = b.Scheme
	rewritten.Host = b.Host
	basePath := strings.TrimRight(b.Path, "/")
	basePath = strings.TrimSuffix(basePath, "/api/v4")
	basePath = strings.TrimRight(basePath, "/")
	if basePath != "" && !strings.HasPrefix(rewritten.Path, basePath+"/") && rewritten.Path != basePath {
		rewritten.Path = basePath + "/" + strings.TrimLeft(rewritten.Path, "/")
	}
	return rewritten.String()
}

func isPublicSCMHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "github.com" || h == "api.github.com" ||
		h == "gitee.com" ||
		h == "gitlab.com"
}
