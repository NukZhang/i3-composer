package scm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// IssuePageLimit 是一轮同步的读取上限，让调用方自己决定何时取下一页。
const IssuePageLimit = 100

// Issue 是按仓库内编号标识的来源快照。
type Issue struct {
	Number   string
	Title    string
	Body     string
	State    string // open | closed
	Revision string // 保留平台的 updated_at 原值，供同步判断内容是否变化。
	Labels   []string
	URL      string
	TypeRaw  string // 保留 GitLab 的 issue_type，供分类时判断平台类型。
}

// IssueType 优先采用团队标注的缺陷标签，并保留判定依据供需求同步使用。
func IssueType(issue Issue) (typ, typeFrom string) {
	for _, label := range issue.Labels {
		switch strings.ToLower(strings.TrimSpace(label)) {
		case "bug", "defect", "bugfix":
			return "defect", "label"
		}
	}
	if strings.EqualFold(issue.TypeRaw, "incident") {
		return "defect", "issueType"
	}
	return "feature", "default"
}

// IssueList 的 More 表示平台还有下一页，即使当前页的条目都是 PR。
type IssueList struct {
	Issues []Issue
	More   bool
}

// Issues 从绑定的仓库读取一页开放和关闭的 Issue，页码从 1 开始。
func Issues(ctx context.Context, client *http.Client, ref Ref, page int) (IssueList, error) {
	if ref.Provider == gitcred.GiteeProvider {
		return IssueList{}, gitcred.ErrGiteeReadOnly
	}
	base, err := ref.apiBase()
	if err != nil {
		return IssueList{}, err
	}
	query := fmt.Sprintf("?state=all&per_page=%d&page=%d", IssuePageLimit, max(1, page))
	if ref.Provider == "github" {
		u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/issues" + query
		return issuesGitHub(ctx, client, ref, u)
	}
	u := base + "/projects/" + url.PathEscape(ref.Repo) + "/issues" + query
	return issuesGitLab(ctx, client, ref, u)
}

func issuesGitHub(ctx context.Context, client *http.Client, ref Ref, u string) (IssueList, error) {
	var rows []struct {
		Number    int64  `json:"number"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		State     string `json:"state"`
		UpdatedAt string `json:"updated_at"`
		HTMLURL   string `json:"html_url"`
		Labels    []struct {
			Name string `json:"name"`
		} `json:"labels"`
		PullRequest json.RawMessage `json:"pull_request"`
	}
	headers, err := readIssuePage(ctx, client, ref, u, &rows)
	if err != nil {
		return IssueList{}, err
	}
	// 一页可能全是 PR，是否还有下一页由平台的 Link 决定。
	out := IssueList{Issues: make([]Issue, 0, len(rows)), More: hasNextIssueLink(headers)}
	for _, row := range rows {
		if row.PullRequest != nil {
			continue
		}
		labels := make([]string, len(row.Labels))
		for i, label := range row.Labels {
			labels[i] = label.Name
		}
		out.Issues = append(out.Issues, Issue{
			Number: strconv.FormatInt(row.Number, 10), Title: row.Title, Body: row.Body, State: row.State,
			Revision: row.UpdatedAt, Labels: labels, URL: row.HTMLURL,
		})
	}
	return out, nil
}

func issuesGitLab(ctx context.Context, client *http.Client, ref Ref, u string) (IssueList, error) {
	var rows []struct {
		IID         int64    `json:"iid"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		State       string   `json:"state"`
		UpdatedAt   string   `json:"updated_at"`
		Labels      []string `json:"labels"`
		WebURL      string   `json:"web_url"`
		IssueType   string   `json:"issue_type"`
	}
	headers, err := readIssuePage(ctx, client, ref, u, &rows)
	if err != nil {
		return IssueList{}, err
	}
	// GitLab 可能省略分页辅助头，保留 Link 作为下一页的依据。
	more := hasNextIssueLink(headers)
	if next := strings.TrimSpace(headers.Get("X-Next-Page")); next != "" {
		more = next != "0"
	}
	out := IssueList{Issues: make([]Issue, 0, len(rows)), More: more}
	for _, row := range rows {
		state := row.State
		if state == "opened" {
			state = "open"
		}
		out.Issues = append(out.Issues, Issue{
			Number: strconv.FormatInt(row.IID, 10), Title: row.Title, Body: row.Description, State: state,
			Revision: row.UpdatedAt, Labels: row.Labels, URL: row.WebURL, TypeRaw: row.IssueType,
		})
	}
	return out, nil
}

func readIssuePage(ctx context.Context, client *http.Client, ref Ref, u string, out any) (http.Header, error) {
	raw, headers, err := ref.doRaw(ctx, client, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("读取 Issue 列表：%w", err)
	}
	if err := jsonUnmarshal(raw, out); err != nil {
		return nil, fmt.Errorf("解析 Issue 列表：%w", err)
	}
	return headers, nil
}

func hasNextIssueLink(headers http.Header) bool {
	for _, link := range headers.Values("Link") {
		if strings.Contains(link, `; rel="next"`) {
			return true
		}
	}
	return false
}
