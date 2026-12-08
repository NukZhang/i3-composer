package scm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 交付评审（005）：一次交付推成一个 PR/MR，之后读回评审与合并状态。
//
// 归一化的 Review 只有三态：open / merged / closed。
// 「closed 但 merged=false」就是「评审未通过」，这一层不替它下结论——那是页面的措辞；
// 这里只如实给出两个字段（状态与是否合并），让上层能分开表达「关了」与「合了」。

// ReviewRequest 是一次开评审需要的全部输入。
type ReviewRequest struct {
	Ref
	Head  string // 源分支
	Base  string // 目标分支
	Title string
	Body  string
}

// ReviewRef 定位一个已存在的评审。
type ReviewRef struct {
	Ref
	Number string
}

// Review 是归一化后的评审状态。
type Review struct {
	Number string
	URL    string
	State  string // open | merged | closed
	Merged bool
	Head   string
	Base   string
}

// CreateReview 开一个 PR/MR。
//
// 失败必须带平台原文：分支保护、已存在相同评审、无权限都是「人要去仓库里解决的问题」，
// 抹成一句「发起失败」等于让人猜（FR-015）。
func CreateReview(ctx context.Context, client *http.Client, req ReviewRequest) (Review, error) {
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
		return Review{Number: fmt.Sprint(out.IID), URL: out.WebURL,
			State: normalizeState(out.State, false), Head: req.Head, Base: req.Base}, nil
	}
	return Review{}, fmt.Errorf("不支持的提供方 %q", req.Provider)
}

// FindDeliveryReview 处理重复发起和远端已接单但响应丢失。只认同仓库、同一对分支和同一交付标识。
func FindDeliveryReview(ctx context.Context, client *http.Client, req ReviewRequest, marker string) (*Review, error) {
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
			if review.Head != req.Head || review.Base != req.Base || (known && !sameRepo) {
				continue
			}
			// 平台可能规范化换行，标识仍须是正文中独立的一行。
			description = strings.ReplaceAll(description, "\r\n", "\n")
			if !known || !strings.Contains("\n"+description+"\n", "\n"+marker+"\n") ||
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
	Repo struct {
		Name string `json:"full_name"`
	} `json:"repo"`
}

type deliveryReviewRow struct {
	Number        int          `json:"number"`
	IID           int          `json:"iid"`
	HTMLURL       string       `json:"html_url"`
	WebURL        string       `json:"web_url"`
	Body          string       `json:"body"`
	Description   string       `json:"description"`
	State         string       `json:"state"`
	MergedAt      string       `json:"merged_at"`
	Head          reviewBranch `json:"head"`
	Base          reviewBranch `json:"base"`
	SourceBranch  string       `json:"source_branch"`
	TargetBranch  string       `json:"target_branch"`
	SourceProject int          `json:"source_project_id"`
	TargetProject int          `json:"target_project_id"`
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
	base, err := ref.apiBase()
	if err != nil {
		return Review{}, err
	}
	switch ref.Provider {
	case "github":
		var out struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
			State   string `json:"state"`
			Merged  bool   `json:"merged"`
			Head    struct {
				Ref string `json:"ref"`
			} `json:"head"`
			Base struct {
				Ref string `json:"ref"`
			} `json:"base"`
		}
		u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/pulls/" + url.PathEscape(ref.Number)
		if err := ref.do(ctx, client, http.MethodGet, u, nil, &out); err != nil {
			return Review{}, fmt.Errorf("读取评审 %s：%w", ref.Number, err)
		}
		return Review{Number: fmt.Sprint(out.Number), URL: out.HTMLURL,
			State: normalizeState(out.State, out.Merged), Merged: out.Merged,
			Head: out.Head.Ref, Base: out.Base.Ref}, nil
	case "gitlab":
		var out struct {
			IID    int    `json:"iid"`
			WebURL string `json:"web_url"`
			State  string `json:"state"`
		}
		u := base + "/projects/" + url.PathEscape(ref.Repo) + "/merge_requests/" + url.PathEscape(ref.Number)
		if err := ref.do(ctx, client, http.MethodGet, u, nil, &out); err != nil {
			return Review{}, fmt.Errorf("读取评审 %s：%w", ref.Number, err)
		}
		// GitLab 没有单独的 merged 字段：state 直接给 merged，并且合并后再关闭仍是 merged。
		merged := strings.EqualFold(out.State, "merged")
		return Review{Number: fmt.Sprint(out.IID), URL: out.WebURL,
			State: normalizeState(out.State, merged), Merged: merged}, nil
	}
	return Review{}, fmt.Errorf("不支持的提供方 %q", ref.Provider)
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
