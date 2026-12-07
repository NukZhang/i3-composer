package scm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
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
	case "open", "opened":
		return "open"
	case "closed":
		return "closed"
	case "merged":
		return "merged"
	}
	return "unknown"
}
