package scm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// Issue 写回（Gitee #IL2RJ4）：平台内提的缺陷要能写成仓库里的 issue，
// 交付完成后能评论、能关闭。
//
// 三条边界：
//  1. Gitee 只读。它能读公开仓库的 issue，但没有受控的写入通道；
//     这里明确回「需绑定 GitLab/GitHub 仓库」，不静默失败，也不假装写成功。
//  2. 幂等靠正文里的标记，不靠平台。GitLab 与 GitHub 的建单接口都没有幂等键，
//     重复点一次就会多一条 issue；所以正文里带一行不可见的 key，
//     建单前先用它回查一遍（与交付评审认交付标识同一套做法）。
//  3. 失败必须带平台原文。401 是凭据失效、403 是无权限、404 是仓库路径不对，
//     抹成一句「创建失败」等于让人猜。

// ErrIssueWriteReadOnly 表示当前绑定的仓库不支持写回 Issue。
//
// 它单独成一个错误：页面要据此说「Gitee 只读，需绑定 GitLab/GitHub 仓库」，
// 而不是和「凭据失效」「无权限」混成同一条提示。
var ErrIssueWriteReadOnly = errors.New("Gitee 只读，需绑定 GitLab 或 GitHub 仓库才能写回 Issue")

// IssueWriteRequest 是建一条 issue 需要的全部输入。
type IssueWriteRequest struct {
	Ref
	Title     string
	Body      string
	Labels    []string
	Assignees []string
	// Key 是同一次业务动作的幂等标识（如缺陷号）。非空时建单前先回查。
	Key string
}

// IssueWriteResult 区分「这次新建的」与「已经建过的」：
// 重复点击不能建出第二条，调用方仍要拿到同一条 issue 的编号与链接。
type IssueWriteResult struct {
	Issue
	Created bool
}

// IssueMarker 是写进正文的幂等标记。
//
// 用 HTML 注释：GitLab 与 GitHub 都会在渲染时隐藏它，
// 但按正文检索时仍能原样命中。
func IssueMarker(key string) string {
	return "<!-- i3-issue-key:" + strings.TrimSpace(key) + " -->"
}

// CreateIssue 在绑定仓库建一条 issue；带 Key 时先按标记回查，已存在就原样返回。
func CreateIssue(ctx context.Context, client *http.Client, req IssueWriteRequest) (IssueWriteResult, error) {
	if req.Provider == gitcred.GiteeProvider {
		return IssueWriteResult{}, fmt.Errorf("%w：%w", ErrIssueWriteReadOnly, gitcred.ErrGiteeReadOnly)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return IssueWriteResult{}, fmt.Errorf("创建 Issue 需要标题")
	}
	req.Key = strings.TrimSpace(req.Key)
	if req.Key != "" {
		found, err := findIssueByMarker(ctx, client, req.Ref, req.Key)
		if err != nil {
			// 回查失败不能退化成「直接建」：那会在回查本就失败时建出重复单。
			return IssueWriteResult{}, fmt.Errorf("回查已有 Issue：%w", err)
		}
		if found != nil {
			return IssueWriteResult{Issue: *found, Created: false}, nil
		}
	}
	base, err := req.apiBase()
	if err != nil {
		return IssueWriteResult{}, err
	}
	body := strings.TrimSpace(req.Body)
	if req.Key != "" {
		// 标记放在正文末尾：人读正文时它藏在渲染结果之外，检索时仍在。
		body = strings.TrimSpace(body + "\n\n" + IssueMarker(req.Key))
	}
	switch req.Provider {
	case "github":
		return createIssueGitHub(ctx, client, req, base, title, body)
	case "gitlab":
		return createIssueGitLab(ctx, client, req, base, title, body)
	}
	return IssueWriteResult{}, fmt.Errorf("不支持的提供方 %q", req.Provider)
}

func createIssueGitHub(ctx context.Context, client *http.Client, req IssueWriteRequest, base, title, body string) (IssueWriteResult, error) {
	payload := map[string]any{"title": title}
	if body != "" {
		payload["body"] = body
	}
	if labels := cleanList(req.Labels); len(labels) > 0 {
		payload["labels"] = labels
	}
	if assignees := cleanList(req.Assignees); len(assignees) > 0 {
		payload["assignees"] = assignees
	}
	var out struct {
		Number  int64  `json:"number"`
		HTMLURL string `json:"html_url"`
		State   string `json:"state"`
	}
	u := base + "/repos/" + strings.Trim(req.Repo, "/") + "/issues"
	if err := req.do(ctx, client, http.MethodPost, u, payload, &out); err != nil {
		return IssueWriteResult{}, fmt.Errorf("创建 Issue：%w", err)
	}
	if out.Number <= 0 || out.HTMLURL == "" {
		// 平台回了 2xx 却没给编号：没有回执就没法回写，不能说「建好了」。
		return IssueWriteResult{}, fmt.Errorf("创建 Issue：平台未返回编号与链接")
	}
	return IssueWriteResult{Created: true, Issue: Issue{Number: strconv.FormatInt(out.Number, 10), Title: title,
		URL: out.HTMLURL, State: normalizeIssueState(out.State)}}, nil
}

func createIssueGitLab(ctx context.Context, client *http.Client, req IssueWriteRequest, base, title, body string) (IssueWriteResult, error) {
	payload := map[string]any{"title": title}
	if body != "" {
		payload["description"] = body
	}
	if labels := cleanList(req.Labels); len(labels) > 0 {
		payload["labels"] = strings.Join(labels, ",")
	}
	if assignees := cleanList(req.Assignees); len(assignees) > 0 {
		ids, err := gitlabAssigneeIDs(ctx, client, req, base, assignees)
		if err != nil {
			return IssueWriteResult{}, err
		}
		payload["assignee_ids"] = ids
	}
	var out struct {
		IID    int64  `json:"iid"`
		WebURL string `json:"web_url"`
		State  string `json:"state"`
	}
	u := base + "/projects/" + url.PathEscape(req.Repo) + "/issues"
	if err := req.do(ctx, client, http.MethodPost, u, payload, &out); err != nil {
		return IssueWriteResult{}, fmt.Errorf("创建 Issue：%w", err)
	}
	if out.IID <= 0 || out.WebURL == "" {
		return IssueWriteResult{}, fmt.Errorf("创建 Issue：平台未返回编号与链接")
	}
	return IssueWriteResult{Created: true, Issue: Issue{Number: strconv.FormatInt(out.IID, 10), Title: title,
		URL: normalizeReviewURL(out.WebURL, req.BaseURL), State: normalizeIssueState(out.State)}}, nil
}

// gitlabAssigneeIDs 把用户名换成 GitLab 的用户数字 ID：建单接口只认 ID。
// 看不懂的指派是「人要去仓库里解决的问题」，所以这里逐名解析、点名说哪个找不到。
func gitlabAssigneeIDs(ctx context.Context, client *http.Client, req IssueWriteRequest, base string, names []string) ([]int64, error) {
	out := make([]int64, 0, len(names))
	for _, name := range names {
		var rows []struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		}
		u := base + "/users?username=" + url.QueryEscape(name)
		if err := req.do(ctx, client, http.MethodGet, u, nil, &rows); err != nil {
			return nil, fmt.Errorf("查找指派人 %s：%w", name, err)
		}
		if len(rows) == 0 || rows[0].ID <= 0 || !strings.EqualFold(rows[0].Username, name) {
			return nil, fmt.Errorf("指派人 %s 在仓库所属实例里不存在", name)
		}
		out = append(out, rows[0].ID)
	}
	return out, nil
}

// CommentIssue 在某条 issue 下写一条评论。
func CommentIssue(ctx context.Context, client *http.Client, ref IssueRef, text string) error {
	if ref.Provider == gitcred.GiteeProvider {
		return fmt.Errorf("%w：%w", ErrIssueWriteReadOnly, gitcred.ErrGiteeReadOnly)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("评论内容不能为空")
	}
	number, err := issueNumber(ref)
	if err != nil {
		return err
	}
	base, err := ref.apiBase()
	if err != nil {
		return err
	}
	var endpoint string
	switch ref.Provider {
	case "github":
		endpoint = base + "/repos/" + strings.Trim(ref.Repo, "/") + "/issues/" + number + "/comments"
	case "gitlab":
		endpoint = base + "/projects/" + url.PathEscape(ref.Repo) + "/issues/" + number + "/notes"
	default:
		return fmt.Errorf("不支持的提供方 %q", ref.Provider)
	}
	if err := ref.do(ctx, client, http.MethodPost, endpoint, map[string]any{"body": text}, nil); err != nil {
		return fmt.Errorf("写 Issue 评论：%w", err)
	}
	return nil
}

// CloseIssue 关闭一条 issue。它是人的决定，不由交付流程自动触发——
// 关掉 issue 会改变外部看板上的状态，自动做就等于替人表态。
func CloseIssue(ctx context.Context, client *http.Client, ref IssueRef) error {
	if ref.Provider == gitcred.GiteeProvider {
		return fmt.Errorf("%w：%w", ErrIssueWriteReadOnly, gitcred.ErrGiteeReadOnly)
	}
	number, err := issueNumber(ref)
	if err != nil {
		return err
	}
	base, err := ref.apiBase()
	if err != nil {
		return err
	}
	var method, endpoint string
	var payload any
	switch ref.Provider {
	case "github":
		method = http.MethodPatch
		endpoint = base + "/repos/" + strings.Trim(ref.Repo, "/") + "/issues/" + number
		payload = map[string]any{"state": "closed"}
	case "gitlab":
		method = http.MethodPut
		endpoint = base + "/projects/" + url.PathEscape(ref.Repo) + "/issues/" + number
		payload = map[string]any{"state_event": "close"}
	default:
		return fmt.Errorf("不支持的提供方 %q", ref.Provider)
	}
	if err := ref.do(ctx, client, method, endpoint, payload, nil); err != nil {
		return fmt.Errorf("关闭 Issue：%w", err)
	}
	return nil
}

// IssueRef 定位一条已存在的 issue。
type IssueRef struct {
	Ref
	Number string
}

func issueNumber(ref IssueRef) (string, error) {
	number := strings.TrimSpace(ref.Number)
	if number == "" {
		return "", fmt.Errorf("缺少 Issue 编号")
	}
	if _, err := strconv.ParseInt(number, 10, 64); err != nil {
		// 编号会拼进请求路径。非数字会走到别的接口上，宁可直接拒绝。
		return "", fmt.Errorf("Issue 编号 %q 无效", ref.Number)
	}
	return number, nil
}

// issueMarkerScanPages 是幂等回查的翻页上限。
//
// 为什么不用搜索接口：GitHub 的搜索索引有几秒到几分钟的延迟，刚建的 issue
// 立刻再点一次会搜不到，于是建出第二条——那正是这里要防的事。
// 按 updated 倒序翻列表读正文，没有索引延迟；重复点击发生时，
// 上一次建的那条一定排在前面，头一两页就能命中。
const issueMarkerScanPages = 5

// findIssueByMarker 按正文里的幂等标记回查已有 issue。
//
// 读完一页就判一次；翻到空页、平台说没有下一页，或达到翻页上限才收手。
// 上限内没找到就按「还没建」继续，这是平台的读法，不是本层的猜测。
func findIssueByMarker(ctx context.Context, client *http.Client, ref Ref, key string) (*Issue, error) {
	if ref.Provider == gitcred.GiteeProvider {
		return nil, nil // 只读仓库不参与建单，上面已经拦过，这里不为它发请求。
	}
	base, err := ref.apiBase()
	if err != nil {
		return nil, err
	}
	marker := IssueMarker(key)
	for page := 1; page <= issueMarkerScanPages; page++ {
		var found *Issue
		var more bool
		switch ref.Provider {
		case "gitlab":
			query := url.Values{
				"state": {"all"}, "per_page": {"100"}, "page": {strconv.Itoa(page)},
				"order_by": {"updated_at"}, "sort": {"desc"},
			}
			u := base + "/projects/" + url.PathEscape(ref.Repo) + "/issues?" + query.Encode()
			raw, headers, err := ref.doRaw(ctx, client, http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			rows, err := decodeIssueRows(ref.Provider, raw)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				if row.Body == "" || !strings.Contains(row.Body, marker) {
					continue
				}
				found = &row
				break
			}
			if next := strings.TrimSpace(headers.Get("X-Next-Page")); next != "" {
				more = next != "0"
			} else {
				more = hasNextIssueLink(headers)
			}
		case "github":
			query := url.Values{
				"state": {"all"}, "per_page": {"100"}, "page": {strconv.Itoa(page)},
				"sort": {"updated"}, "direction": {"desc"},
			}
			u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/issues?" + query.Encode()
			raw, headers, err := ref.doRaw(ctx, client, http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			rows, err := decodeIssueRows(ref.Provider, raw)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				if row.Body == "" || !strings.Contains(row.Body, marker) {
					continue
				}
				found = &row
				break
			}
			more = hasNextIssueLink(headers)
		default:
			return nil, fmt.Errorf("不支持的提供方 %q", ref.Provider)
		}
		if found != nil {
			if ref.Provider == "gitlab" {
				found.URL = normalizeReviewURL(found.URL, ref.BaseURL)
			}
			return found, nil
		}
		if !more {
			return nil, nil
		}
	}
	return nil, nil
}

// decodeIssueRows 把一页 issue 回执解成归一化的 Issue。
//
// 两个平台字段名不同（iid/description/web_url 与 number/body/html_url），
// 但比对幂等标记只需要正文、编号与链接。GitHub 的列表里混着 PR，
// 它们不会带建单标记，本层直接跳过。
func decodeIssueRows(provider string, raw []byte) ([]Issue, error) {
	type gitlabRow struct {
		IID         int64    `json:"iid"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		State       string   `json:"state"`
		WebURL      string   `json:"web_url"`
		UpdatedAt   string   `json:"updated_at"`
		Labels      []string `json:"labels"`
	}
	type githubRow struct {
		Number      int64  `json:"number"`
		Title       string `json:"title"`
		Body        string `json:"body"`
		State       string `json:"state"`
		HTMLURL     string `json:"html_url"`
		UpdatedAt   string `json:"updated_at"`
		PullRequest any    `json:"pull_request"`
	}
	switch provider {
	case "gitlab":
		var rows []gitlabRow
		if err := jsonUnmarshal(raw, &rows); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(rows))
		for _, row := range rows {
			out = append(out, Issue{Number: strconv.FormatInt(row.IID, 10), Title: row.Title,
				Body: row.Description, State: normalizeIssueState(row.State), Revision: row.UpdatedAt,
				Labels: row.Labels, URL: row.WebURL})
		}
		return out, nil
	case "github":
		var rows []githubRow
		if err := jsonUnmarshal(raw, &rows); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(rows))
		for _, row := range rows {
			if row.PullRequest != nil {
				continue
			}
			out = append(out, Issue{Number: strconv.FormatInt(row.Number, 10), Title: row.Title,
				Body: row.Body, State: normalizeIssueState(row.State), Revision: row.UpdatedAt, URL: row.HTMLURL})
		}
		return out, nil
	}
	return nil, fmt.Errorf("不支持的提供方 %q", provider)
}

// normalizeIssueState 把两家平台的状态词收成 open / closed。
func normalizeIssueState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "open", "opened", "reopened":
		return "open"
	case "closed":
		return "closed"
	}
	return strings.ToLower(strings.TrimSpace(state))
}

// cleanList 去掉空白项并去重，让提交给平台的标签 / 指派顺序确定。
func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
