package scm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// DefaultGitLab 表示未手动绑定外部 Git 仓库时，交付单元默认托管的目标 GitLab 群组配置。
// 令牌仅在服务端内存持有，绝不写入账本或返回给前端。
type DefaultGitLab struct {
	BaseURL    string
	Group      string
	Token      string
	Branch     string
	Visibility string
}

// PublicSummary 返回可安全暴露给前端的脱敏配置摘要。
func (c *DefaultGitLab) PublicSummary() map[string]any {
	if c == nil {
		return map[string]any{"enabled": false}
	}
	return map[string]any{
		"enabled": true,
		"baseUrl": c.BaseURL,
		"group":   c.Group,
		"branch":  c.Branch,
	}
}

// LoadDefaultGitLabFromEnv 从环境变量加载默认 GitLab 托管配置。
// 未配置 I3_DEFAULT_GITLAB_URL 与 I3_DEFAULT_GITLAB_GROUP 时返回 (nil, nil)，表示关闭默认托管。
func LoadDefaultGitLabFromEnv() (*DefaultGitLab, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("I3_DEFAULT_GITLAB_URL")), "/")
	group := strings.Trim(strings.TrimSpace(os.Getenv("I3_DEFAULT_GITLAB_GROUP")), "/")
	token := strings.TrimSpace(os.Getenv("I3_DEFAULT_GITLAB_TOKEN"))
	tokenFile := strings.TrimSpace(os.Getenv("I3_DEFAULT_GITLAB_TOKEN_FILE"))

	if baseURL == "" && group == "" && token == "" && tokenFile == "" {
		return nil, nil
	}
	if baseURL == "" {
		return nil, errors.New("启用默认 GitLab 托管需要设置 I3_DEFAULT_GITLAB_URL")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return nil, fmt.Errorf("I3_DEFAULT_GITLAB_URL 无效：%q", baseURL)
	}
	if group == "" {
		return nil, errors.New("启用默认 GitLab 托管需要设置 I3_DEFAULT_GITLAB_GROUP")
	}
	if token == "" && tokenFile != "" {
		raw, err := os.ReadFile(tokenFile)
		if err != nil {
			return nil, fmt.Errorf("读取默认 GitLab 令牌文件失败：%w", err)
		}
		token = strings.TrimSpace(string(raw))
	}
	if token == "" {
		return nil, errors.New("启用默认 GitLab 托管需要设置 I3_DEFAULT_GITLAB_TOKEN 或 I3_DEFAULT_GITLAB_TOKEN_FILE")
	}
	branch := strings.TrimSpace(os.Getenv("I3_DEFAULT_GITLAB_BRANCH"))
	if branch == "" {
		branch = "main"
	}
	visibility := strings.TrimSpace(os.Getenv("I3_DEFAULT_GITLAB_VISIBILITY"))
	switch visibility {
	case "", "private", "internal", "public":
		if visibility == "" {
			visibility = "private"
		}
	default:
		return nil, fmt.Errorf("I3_DEFAULT_GITLAB_VISIBILITY 无效：%q（仅支持 private/internal/public）", visibility)
	}
	return &DefaultGitLab{
		BaseURL:    baseURL,
		Group:      group,
		Token:      token,
		Branch:     branch,
		Visibility: visibility,
	}, nil
}

// GitLabProjectRequest 是确保某个交付单元在目标 GitLab 群组下拥有独立仓库的请求。
type GitLabProjectRequest struct {
	BaseURL       string
	Token         string
	GroupPath     string
	Slug          string
	Name          string
	Description   string
	Visibility    string
	DefaultBranch string
}

// GitLabProject 是 GitLab 群组下创建或查回的项目信息。
type GitLabProject struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	Path              string `json:"path"`
	PathWithNamespace string `json:"path_with_namespace"`
	WebURL            string `json:"web_url"`
	DefaultBranch     string `json:"default_branch"`
	Created           bool   `json:"created"`
}

var (
	nonSlugRe          = regexp.MustCompile(`[^a-z0-9-]+`)
	multiDashRe        = regexp.MustCompile(`-{2,}`)
	gitlabBadNameChars = regexp.MustCompile(`[^\p{L}\p{N}_.\-\s+]+`)
	multiSpaceRe       = regexp.MustCompile(`\s+`)
)

// GitLabRepoSlug 将单元 ID 规范化为合法且唯一的 GitLab 项目路径（path）。
func GitLabRepoSlug(unitID string) string {
	s := strings.ToLower(strings.TrimSpace(unitID))
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = multiDashRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "i3-unit"
	}
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

// GitLabProjectDisplayName 生成符合 GitLab 命名规范且群组内不撞名的项目展示名。
// GitLab 仅允许字母、数字、空格与 _.-+，且同群组下 name 必须唯一，故拼接 unitID 避免重名冲突。
func GitLabProjectDisplayName(unitName, unitID string) string {
	slug := GitLabRepoSlug(unitID)
	clean := gitlabBadNameChars.ReplaceAllString(strings.TrimSpace(unitName), " ")
	clean = multiSpaceRe.ReplaceAllString(strings.TrimSpace(clean), " ")
	clean = strings.Trim(clean, "._-+ ")
	if clean == "" || strings.EqualFold(clean, slug) {
		return slug
	}
	full := clean + " - " + slug
	if runes := []rune(full); len(runes) > 120 {
		full = strings.TrimSpace(string(runes[:120]))
	}
	return full
}

// EnsureGitLabProject 幂等地确保目标 GitLab 群组下存在对应仓库：已存在则直接返回，不存在则创建并初始化默认分支。
func EnsureGitLabProject(ctx context.Context, client *http.Client, req GitLabProjectRequest) (GitLabProject, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	group := strings.Trim(strings.TrimSpace(req.GroupPath), "/")
	slug := GitLabRepoSlug(req.Slug)
	if baseURL == "" || group == "" || strings.TrimSpace(req.Token) == "" {
		return GitLabProject{}, errors.New("GitLab 地址、群组路径与访问令牌均不能为空")
	}
	fullPath := group + "/" + slug
	ref := Ref{Provider: "gitlab", BaseURL: baseURL, Repo: fullPath, Token: req.Token}
	apiBase, err := ref.apiBase()
	if err != nil {
		return GitLabProject{}, err
	}

	// 1) 先查仓库是否已经存在，保证幂等。
	if existing, ok, err := getGitLabProject(ctx, client, ref, apiBase+"/projects/"+url.PathEscape(fullPath)); err != nil {
		return GitLabProject{}, err
	} else if ok {
		return existing, nil
	}

	// 2) 查询目标群组的 namespace_id。
	var grp struct {
		ID int64 `json:"id"`
	}
	if err := ref.do(ctx, client, http.MethodGet, apiBase+"/groups/"+url.PathEscape(group), nil, &grp); err != nil {
		return GitLabProject{}, fmt.Errorf("读取 GitLab 群组 %s 失败：%w", group, err)
	}
	if grp.ID <= 0 {
		return GitLabProject{}, fmt.Errorf("GitLab 群组 %s 未返回有效的 namespace_id", group)
	}

	// 3) 在群组下创建仓库并初始化 README，确保默认分支立刻可用。
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = slug
	}
	visibility := strings.TrimSpace(req.Visibility)
	if visibility == "" {
		visibility = "private"
	}
	defaultBranch := strings.TrimSpace(req.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	body := map[string]any{
		"name":                   name,
		"path":                   slug,
		"namespace_id":           grp.ID,
		"description":            strings.TrimSpace(req.Description),
		"visibility":             visibility,
		"initialize_with_readme": true,
		"default_branch":         defaultBranch,
	}
	var created GitLabProject
	if err := ref.do(ctx, client, http.MethodPost, apiBase+"/projects", body, &created); err != nil {
		// 并发建仓或名称冲突时再回查一次 path：若目标仓库已就绪则直接复用。
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.status == http.StatusBadRequest {
			if existing, ok, getErr := getGitLabProject(ctx, client, ref, apiBase+"/projects/"+url.PathEscape(fullPath)); getErr == nil && ok {
				return existing, nil
			}
		}
		return GitLabProject{}, fmt.Errorf("在 GitLab 群组 %s 创建仓库 %s 失败：%w", group, slug, err)
	}
	created.Created = true
	if created.PathWithNamespace == "" {
		created.PathWithNamespace = fullPath
	}
	// GitLab 容器内 external_url 常为内部域名（如 http://gitlab.test:8929），
	// 统一按外部可达的 BaseURL 拼出浏览器可直接打开的 WebURL。
	created.WebURL = baseURL + "/" + strings.TrimLeft(created.PathWithNamespace, "/")
	if created.DefaultBranch == "" {
		created.DefaultBranch = defaultBranch
	}
	return created, nil
}

func getGitLabProject(ctx context.Context, client *http.Client, ref Ref, u string) (GitLabProject, bool, error) {
	var out GitLabProject
	err := ref.do(ctx, client, http.MethodGet, u, nil, &out)
	if err != nil {
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
			return GitLabProject{}, false, nil
		}
		return GitLabProject{}, false, err
	}
	if out.PathWithNamespace == "" {
		out.PathWithNamespace = ref.Repo
	}
	out.WebURL = strings.TrimRight(ref.BaseURL, "/") + "/" + strings.TrimLeft(out.PathWithNamespace, "/")
	return out, true, nil
}

// gitlabBranchFileSet 分页拉取指定分支的现有文件路径集合，供 commitGitLab 区分 create/update。
// 返回 exists=false 表示分支不存在或空仓库（HTTP 404）。
func gitlabBranchFileSet(ctx context.Context, client *http.Client, ref Ref, branch string) (map[string]bool, bool, error) {
	if strings.TrimSpace(branch) == "" {
		return nil, false, nil
	}
	base, err := ref.apiBase()
	if err != nil {
		return nil, false, err
	}
	files := map[string]bool{}
	page := 1
	for page <= 50 {
		u := base + "/projects/" + url.PathEscape(ref.Repo) + "/repository/tree?ref=" +
			url.QueryEscape(branch) + "&recursive=true&per_page=100&page=" + strconv.Itoa(page)
		raw, hdr, err := ref.doRaw(ctx, client, http.MethodGet, u, nil)
		if err != nil {
			var statusErr *httpStatusError
			if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
				if page == 1 {
					return nil, false, nil
				}
				break
			}
			return nil, false, err
		}
		var entries []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, false, err
		}
		for _, e := range entries {
			if e.Type == "blob" && e.Path != "" {
				files[e.Path] = true
			}
		}
		next := strings.TrimSpace(hdr.Get("X-Next-Page"))
		if next == "" {
			break
		}
		n, err := strconv.Atoi(next)
		if err != nil || n <= page {
			break
		}
		page = n
	}
	return files, true, nil
}
