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

// 版本视图的仓库读取（Gitee #IL2RJH）：里程碑清单与「哪条 issue 属于哪个里程碑」。
//
// 这一组全是读能力，和 Issues 的需求同步路径分开放：
//   - Issues 是需求同步的入口，Gitee 上它仍然只读拒绝（写回未接入，见 issues.go）；
//   - 版本视图只需要看，所以 Gitee 走 gitcred.GiteeGET + 绑定凭据，可以读。
//
// 不在这里判「1.0 包含什么」：仓库只回答「里程碑叫什么、哪些 issue 挂上去了」，
// 版本之间怎么算完成、什么叫阻塞，由 internal/domain/version_view.go 的纯函数判。

// Milestone 是仓库上的一个里程碑。
//
// 只保留页面与基线文档对得上的字段：标题、描述、状态、截止日、链接。
// 里程碑自己的 open/closed 计数不读——Gitee 与 GitLab 的计数口径不同
// （GitLab 根本不返回），拿它当版本完成度会出现同一页面两套数字。
type Milestone struct {
	Title       string
	Description string
	State       string // open | closed（GitLab 的 active 归一成 open）
	DueOn       string // 平台原值（日期或空）
	URL         string
}

// MilestoneList 的 More 表示平台还有下一页。
type MilestoneList struct {
	Milestones []Milestone
	More       bool
}

// GiteeMilestones 读 Gitee 仓库的全部里程碑（含已关闭）。
func GiteeMilestones(ctx context.Context, client *http.Client, ref Ref, page int) (MilestoneList, error) {
	if ref.Provider != gitcred.GiteeProvider {
		return MilestoneList{}, gitcred.ErrGiteeReadOnly
	}
	base, err := ref.repositoryURL()
	if err != nil {
		return MilestoneList{}, err
	}
	u := base + "/milestones?state=all&per_page=" + strconv.Itoa(IssuePageLimit) +
		"&page=" + strconv.Itoa(max(1, page))
	var rows []struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		State       string `json:"state"`
		DueOn       string `json:"due_on"`
		HTMLURL     string `json:"html_url"`
	}
	headers, err := readMilestonePage(ctx, client, ref, u, &rows)
	if err != nil {
		return MilestoneList{}, err
	}
	out := MilestoneList{Milestones: make([]Milestone, 0, len(rows)), More: pageMore(headers, max(1, page), len(rows))}
	for _, row := range rows {
		out.Milestones = append(out.Milestones, Milestone{
			Title: strings.TrimSpace(row.Title), Description: row.Description,
			State: normalizeMilestoneState(row.State), DueOn: row.DueOn, URL: row.HTMLURL,
		})
	}
	return out, nil
}

// Milestones 读一页里程碑：Gitee 走固定公开接口，GitHub / GitLab 走各自 API。
func Milestones(ctx context.Context, client *http.Client, ref Ref, page int) (MilestoneList, error) {
	switch ref.Provider {
	case gitcred.GiteeProvider:
		return GiteeMilestones(ctx, client, ref, page)
	case "github", "gitlab":
		base, err := ref.apiBase()
		if err != nil {
			return MilestoneList{}, err
		}
		query := "?state=all&per_page=" + strconv.Itoa(IssuePageLimit) + "&page=" + strconv.Itoa(max(1, page))
		u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/milestones" + query
		dueField := "due_on"
		if ref.Provider == "gitlab" {
			u = base + "/projects/" + url.PathEscape(ref.Repo) + "/milestones" + query
			dueField = "due_date"
		}
		var rows []map[string]any
		headers, err := readMilestonePage(ctx, client, ref, u, &rows)
		if err != nil {
			return MilestoneList{}, err
		}
		more := pageMore(headers, max(1, page), len(rows))
		if next := strings.TrimSpace(headers.Get("X-Next-Page")); next != "" {
			more = next != "0"
		}
		out := MilestoneList{Milestones: make([]Milestone, 0, len(rows)), More: more}
		for _, row := range rows {
			title, _ := row["title"].(string)
			// GitHub 的 description、GitLab 的 description 都可能为 null：
			// 类型断言失败时留空，不把「没描述」写成解析失败。
			description, _ := row["description"].(string)
			state, _ := row["state"].(string)
			due, _ := row[dueField].(string)
			href, _ := row["html_url"].(string)
			if ref.Provider == "gitlab" {
				href, _ = row["web_url"].(string)
			}
			out.Milestones = append(out.Milestones, Milestone{
				Title: strings.TrimSpace(title), Description: description,
				State: normalizeMilestoneState(state), DueOn: due, URL: href,
			})
		}
		return out, nil
	default:
		return MilestoneList{}, fmt.Errorf("不支持的提供方 %q", ref.Provider)
	}
}

// GiteeIssues 读一页 Gitee issue（全部状态），带里程碑标题与平台状态原文。
//
// 与 Issues 分开：Issues 的 Gitee 分支承担「需求同步未接入」的拒绝语义，
// 这里只是版本视图的读。凭据、公开仓库复核、错误文案都沿用 Gitee 的既有路径。
func GiteeIssues(ctx context.Context, client *http.Client, ref Ref, page int) (IssueList, error) {
	if ref.Provider != gitcred.GiteeProvider {
		return IssueList{}, gitcred.ErrGiteeReadOnly
	}
	base, err := ref.repositoryURL()
	if err != nil {
		return IssueList{}, err
	}
	u := base + "/issues?state=all&per_page=" + strconv.Itoa(IssuePageLimit) + "&page=" + strconv.Itoa(max(1, page))
	var rows []struct {
		Number    string `json:"number"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		State     string `json:"state"`
		IssueStat string `json:"issue_state"`
		UpdatedAt string `json:"updated_at"`
		HTMLURL   string `json:"html_url"`
		Labels    []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Assignee *struct {
			Login string `json:"login"`
		} `json:"assignee"`
		Milestone *struct {
			Title string `json:"title"`
		} `json:"milestone"`
	}
	headers, err := readIssuePage(ctx, client, ref, u, &rows)
	if err != nil {
		return IssueList{}, err
	}
	out := IssueList{Issues: make([]Issue, 0, len(rows)), More: pageMore(headers, max(1, page), len(rows))}
	for _, row := range rows {
		labels := make([]string, 0, len(row.Labels))
		for _, label := range row.Labels {
			if name := strings.TrimSpace(label.Name); name != "" {
				labels = append(labels, name)
			}
		}
		var assignees []string
		if row.Assignee != nil && strings.TrimSpace(row.Assignee.Login) != "" {
			assignees = append(assignees, row.Assignee.Login)
		}
		issue := Issue{
			Number: strings.TrimSpace(row.Number), Title: row.Title, Body: row.Body,
			State: normalizeIssueState(row.State), Revision: row.UpdatedAt, Labels: labels,
			Assignees: assignees, URL: row.HTMLURL, StateRaw: strings.TrimSpace(row.IssueStat),
		}
		if row.Milestone != nil {
			issue.Milestone = strings.TrimSpace(row.Milestone.Title)
		}
		out.Issues = append(out.Issues, issue)
	}
	return out, nil
}

func readMilestonePage(ctx context.Context, client *http.Client, ref Ref, u string, out any) (http.Header, error) {
	raw, headers, err := ref.doRaw(ctx, client, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("读取里程碑列表：%w", err)
	}
	if err := jsonUnmarshal(raw, out); err != nil {
		return nil, fmt.Errorf("解析里程碑列表：%w", err)
	}
	return headers, nil
}

// pageMore 用平台给的总页数判断是否还有下一页；没有该头时退回「本页满了就还有」。
//
// Gitee 两种头都有：total_page 缺省时只能按页大小推断，这时结论标为「可能还有」——
// 版本视图据此显示截断，而不是声称读全了。
func pageMore(headers http.Header, page, rows int) bool {
	total := strings.TrimSpace(headers.Get("total_page"))
	if total == "" {
		total = strings.TrimSpace(headers.Get("Total-Page"))
	}
	if total != "" {
		if n, err := strconv.Atoi(total); err == nil {
			return page < n
		}
	}
	return rows >= IssuePageLimit
}

func normalizeMilestoneState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "closed":
		return "closed"
	case "active", "open":
		return "open"
	default:
		return strings.TrimSpace(state)
	}
}
