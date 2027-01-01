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
	State    string // open | closed | rejected
	Revision string // 保留平台的 updated_at 原值，供同步判断内容是否变化。
	Labels   []string
	// Assignees 是归一化后的指派人用户名（Gitee #IL2RJ4）。
	// 它只用于「这条归谁」的展示与待办归口；读不到就是空，不猜。
	Assignees []string
	URL       string
	TypeRaw   string // 保留 GitLab 的 issue_type，供分类时判断平台类型。
	// Milestone 是平台上的里程碑标题（版本视图，Gitee #IL2RJH）。
	//
	// 只存标题不存编号：版本视图按标题对齐「1.0 / 2.0 / 3.0」，而各平台的编号
	// 毫无可比性（Gitee 的 milestone 编号是仓库内自增的整条 id）。
	// 没有打里程碑就是空，不猜。
	Milestone string
	// StateRaw 保留平台自己的状态原文（Gitee 的 issue_state：待办的/进行中/已完成/已取消）。
	//
	// GitHub / GitLab 只给 open/closed，这一项为空。版本视图要靠它区分
	// 「还没开始」与「在做」，缺这一项时只能按「有指派人就算在做」推算。
	StateRaw string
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
		Assignees []struct {
			Login string `json:"login"`
		} `json:"assignees"`
		// 里程碑标题供版本视图归版（Gitee #IL2RJH）；没挂就是 null。
		Milestone *struct {
			Title string `json:"title"`
		} `json:"milestone"`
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
		assignees := make([]string, 0, len(row.Assignees))
		for _, a := range row.Assignees {
			if a.Login != "" {
				assignees = append(assignees, a.Login)
			}
		}
		issue := Issue{
			Number: strconv.FormatInt(row.Number, 10), Title: row.Title, Body: row.Body, State: row.State,
			Revision: row.UpdatedAt, Labels: labels, Assignees: assignees, URL: row.HTMLURL,
		}
		if row.Milestone != nil {
			issue.Milestone = strings.TrimSpace(row.Milestone.Title)
		}
		out.Issues = append(out.Issues, issue)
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
		Assignees   []struct {
			Username string `json:"username"`
		} `json:"assignees"`
		// GitLab 的里程碑同样只取标题（Gitee #IL2RJH）。
		Milestone *struct {
			Title string `json:"title"`
		} `json:"milestone"`
		WebURL    string `json:"web_url"`
		IssueType string `json:"issue_type"`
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
		assignees := make([]string, 0, len(row.Assignees))
		for _, a := range row.Assignees {
			if a.Username != "" {
				assignees = append(assignees, a.Username)
			}
		}
		issue := Issue{
			Number: strconv.FormatInt(row.IID, 10), Title: row.Title, Body: row.Description, State: state,
			Revision: row.UpdatedAt, Labels: row.Labels, Assignees: assignees, URL: row.WebURL, TypeRaw: row.IssueType,
		}
		if row.Milestone != nil {
			issue.Milestone = strings.TrimSpace(row.Milestone.Title)
		}
		out.Issues = append(out.Issues, issue)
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

// GetIssue 读回单条 Issue 的当前状态（#IL2RJ4）。
//
// 它回答「这条 issue 现在开着还是关了」：双向同步只信仓库里的现状，
// 不把本机记下的状态当成结论。
func GetIssue(ctx context.Context, client *http.Client, ref IssueRef) (Issue, error) {
	if ref.Provider == gitcred.GiteeProvider {
		return Issue{}, gitcred.ErrGiteeReadOnly
	}
	number, err := issueNumber(ref)
	if err != nil {
		return Issue{}, err
	}
	base, err := ref.apiBase()
	if err != nil {
		return Issue{}, err
	}
	switch ref.Provider {
	case "github":
		var row struct {
			Assignees []struct {
				Login string `json:"login"`
			} `json:"assignees"`
			Number    int64  `json:"number"`
			Title     string `json:"title"`
			Body      string `json:"body"`
			State     string `json:"state"`
			UpdatedAt string `json:"updated_at"`
			HTMLURL   string `json:"html_url"`
			Labels    []struct {
				Name string `json:"name"`
			} `json:"labels"`
		}
		u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/issues/" + number
		if err := ref.do(ctx, client, http.MethodGet, u, nil, &row); err != nil {
			return Issue{}, fmt.Errorf("读取 Issue #%s：%w", number, err)
		}
		labels := make([]string, len(row.Labels))
		for i, label := range row.Labels {
			labels[i] = label.Name
		}
		var assignees []string
		for _, a := range row.Assignees {
			if a.Login != "" {
				assignees = append(assignees, a.Login)
			}
		}
		return Issue{Assignees: assignees, Number: strconv.FormatInt(row.Number, 10), Title: row.Title, Body: row.Body,
			State: normalizeIssueState(row.State), Revision: row.UpdatedAt, Labels: labels, URL: row.HTMLURL}, nil
	case "gitlab":
		var row struct {
			Assignees []struct {
				Username string `json:"username"`
			} `json:"assignees"`
			IID         int64    `json:"iid"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			State       string   `json:"state"`
			UpdatedAt   string   `json:"updated_at"`
			Labels      []string `json:"labels"`
			WebURL      string   `json:"web_url"`
			IssueType   string   `json:"issue_type"`
		}
		u := base + "/projects/" + url.PathEscape(ref.Repo) + "/issues/" + number
		if err := ref.do(ctx, client, http.MethodGet, u, nil, &row); err != nil {
			return Issue{}, fmt.Errorf("读取 Issue #%s：%w", number, err)
		}
		var assignees []string
		for _, a := range row.Assignees {
			if a.Username != "" {
				assignees = append(assignees, a.Username)
			}
		}
		return Issue{Assignees: assignees, Number: strconv.FormatInt(row.IID, 10), Title: row.Title, Body: row.Description,
			State: normalizeIssueState(row.State), Revision: row.UpdatedAt, Labels: row.Labels,
			URL: normalizeReviewURL(row.WebURL, ref.BaseURL), TypeRaw: row.IssueType}, nil
	}
	return Issue{}, fmt.Errorf("不支持的提供方 %q", ref.Provider)
}

func hasNextIssueLink(headers http.Header) bool {
	for _, link := range headers.Values("Link") {
		if strings.Contains(link, `; rel="next"`) {
			return true
		}
	}
	return false
}
