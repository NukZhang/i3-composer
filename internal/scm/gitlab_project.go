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
	"time"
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
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	Path                string `json:"path"`
	PathWithNamespace   string `json:"path_with_namespace"`
	Description         string `json:"description,omitempty"`
	WebURL              string `json:"web_url"`
	DefaultBranch       string `json:"default_branch"`
	MarkedForDeletionAt string `json:"marked_for_deletion_at,omitempty"`
	MarkedForDeletionOn string `json:"marked_for_deletion_on,omitempty"`
	Created             bool   `json:"created"`
}

// GitLabDeleteResult 记录删除托管 GitLab 仓库的真实回执（宪法 II：明确区分已永久清除与仅排期延迟删除）。
type GitLabDeleteResult struct {
	FullPath             string `json:"fullPath"`
	ProjectID            int64  `json:"projectId,omitempty"`
	Deleted              bool   `json:"deleted"`
	AlreadyGone          bool   `json:"alreadyGone,omitempty"`
	PermanentlyRemoved   bool   `json:"permanentlyRemoved,omitempty"`
	ScheduledForDeletion bool   `json:"scheduledForDeletion,omitempty"`
	Detail               string `json:"detail,omitempty"`
}

// gitlabDeletePollBackoffs 控制删除后回查 GitLab 确认是否彻底消失的短轮询间隔；单测可覆写以加速。
var gitlabDeletePollBackoffs = []time.Duration{
	250 * time.Millisecond,
	500 * time.Millisecond,
	1 * time.Second,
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

// GetGitLabProject 只读查询指定路径的 GitLab 仓库信息；404 时返回 (zero, false, nil)。
func GetGitLabProject(ctx context.Context, client *http.Client, cfg *DefaultGitLab, fullPath string) (GitLabProject, bool, error) {
	if cfg == nil {
		return GitLabProject{}, false, errors.New("未配置默认 GitLab 托管环境")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	fullPath = strings.Trim(strings.TrimSpace(fullPath), "/")
	if baseURL == "" || strings.TrimSpace(cfg.Token) == "" || fullPath == "" {
		return GitLabProject{}, false, errors.New("GitLab 地址、令牌与仓库路径均不能为空")
	}
	ref := Ref{Provider: "gitlab", BaseURL: baseURL, Repo: fullPath, Token: cfg.Token}
	apiBase, err := ref.apiBase()
	if err != nil {
		return GitLabProject{}, false, err
	}
	return getGitLabProject(ctx, client, ref, apiBase+"/projects/"+url.PathEscape(fullPath))
}

func gitlabProjectMarkedForDeletion(p GitLabProject) bool {
	return strings.TrimSpace(p.MarkedForDeletionAt) != "" || strings.TrimSpace(p.MarkedForDeletionOn) != ""
}

func wrapGitLabDeleteAuthErr(fullPath string, err error) error {
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) && (statusErr.status == http.StatusUnauthorized || statusErr.status == http.StatusForbidden) {
		return fmt.Errorf("无权删除 GitLab 仓库 %s（HTTP %d），请检查 I3_DEFAULT_GITLAB_TOKEN 是否具备 Group Owner / Admin 权限及 api scope：%w",
			fullPath, statusErr.status, err)
	}
	return err
}

// DeleteGitLabProject 幂等地彻底删除托管群组下的 GitLab 仓库（两步清除，兼容自建 GitLab 延迟删除策略）。
//
// 安全防线：
//   - 仅允许删除位于 cfg.Group 命名空间下的仓库，防止越界误删其他群组仓库；
//   - 目标不存在（404）按幂等成功返回；401/403 明确返回权限错误提示检查 I3_DEFAULT_GITLAB_TOKEN；
//   - 首次 DELETE 后若实例将其放入延迟删除回收站（marked_for_deletion_at/on 非空），自动以最新
//     path_with_namespace 发起 permanently_remove=true 二次永久清除；若实例策略禁止立即清除
//     （400/403），如实返回 ScheduledForDeletion=true 及原始错误，绝不谎报已彻底消失。
func DeleteGitLabProject(ctx context.Context, client *http.Client, cfg *DefaultGitLab, fullPath string) (GitLabDeleteResult, error) {
	fullPath = strings.Trim(strings.TrimSpace(fullPath), "/")
	res := GitLabDeleteResult{FullPath: fullPath}
	if cfg == nil {
		return res, errors.New("未配置默认 GitLab 托管环境，拒绝删除远端仓库")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	group := strings.Trim(strings.TrimSpace(cfg.Group), "/")
	if baseURL == "" || group == "" || strings.TrimSpace(cfg.Token) == "" || fullPath == "" {
		return res, errors.New("GitLab 地址、托管群组、访问令牌与仓库路径均不能为空")
	}
	if !strings.HasPrefix(strings.ToLower(fullPath), strings.ToLower(group)+"/") {
		return res, fmt.Errorf("安全拦截：仓库 %s 不属于平台托管群组 %s，拒绝调用远端删除", fullPath, group)
	}

	ref := Ref{Provider: "gitlab", BaseURL: baseURL, Repo: fullPath, Token: cfg.Token}
	apiBase, err := ref.apiBase()
	if err != nil {
		return res, err
	}

	// 1) 查询目标仓库；404 视为已删除（幂等成功）。
	proj, exists, err := getGitLabProject(ctx, client, ref, apiBase+"/projects/"+url.PathEscape(fullPath))
	if err != nil {
		return res, wrapGitLabDeleteAuthErr(fullPath, err)
	}
	if !exists {
		res.Deleted = true
		res.AlreadyGone = true
		res.PermanentlyRemoved = true
		res.Detail = "远端 GitLab 仓库已不存在（幂等完成）"
		return res, nil
	}
	res.ProjectID = proj.ID
	idURL := apiBase + "/projects/" + strconv.FormatInt(proj.ID, 10)

	// 2) 若尚未进入延迟删除态，先发起常规删除 DELETE /api/v4/projects/:id。
	if !gitlabProjectMarkedForDeletion(proj) {
		if err := ref.do(ctx, client, http.MethodDelete, idURL, nil, nil); err != nil {
			var statusErr *httpStatusError
			if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
				res.Deleted = true
				res.AlreadyGone = true
				res.PermanentlyRemoved = true
				res.Detail = "远端 GitLab 仓库已不存在（幂等完成）"
				return res, nil
			}
			return res, wrapGitLabDeleteAuthErr(fullPath, err)
		}
	}

	// 3) 短轮询回查：确认是否已立即消失，或已被 GitLab 标记进入延迟删除回收站。
	cur := proj
	stillExists := true
	for i := 0; i < len(gitlabDeletePollBackoffs); i++ {
		if i > 0 {
			if err := sleepWithContext(ctx, gitlabDeletePollBackoffs[i-1]); err != nil {
				return res, err
			}
		}
		got, ok, err := getGitLabProject(ctx, client, ref, idURL)
		if err != nil {
			return res, wrapGitLabDeleteAuthErr(fullPath, err)
		}
		if !ok {
			stillExists = false
			break
		}
		cur = got
		if gitlabProjectMarkedForDeletion(cur) {
			break
		}
	}
	if !stillExists {
		res.Deleted = true
		res.PermanentlyRemoved = true
		res.Detail = "GitLab 仓库已永久删除"
		return res, nil
	}

	// 4) 若被标记延迟删除，则以 GitLab 最新 path_with_namespace（兼容 -deleted-<id> 改名）
	//    发起二次永久清除 DELETE /api/v4/projects/:id?permanently_remove=true&full_path=...
	if gitlabProjectMarkedForDeletion(cur) {
		currentPath := strings.Trim(strings.TrimSpace(cur.PathWithNamespace), "/")
		if currentPath == "" {
			currentPath = fullPath
		}
		permURL := idURL + "?permanently_remove=true&full_path=" + url.QueryEscape(currentPath)
		if err := ref.do(ctx, client, http.MethodDelete, permURL, nil, nil); err != nil {
			var statusErr *httpStatusError
			if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
				res.Deleted = true
				res.PermanentlyRemoved = true
				res.Detail = "GitLab 仓库已完成两步永久清除"
				return res, nil
			}
			if errors.As(err, &statusErr) && (statusErr.status == http.StatusBadRequest || statusErr.status == http.StatusForbidden) {
				// 宪法 II：实例策略禁止立即清除时绝不谎报已彻底清除，如实回传 ScheduledForDeletion 与原因。
				res.Deleted = true
				res.ScheduledForDeletion = true
				res.Detail = fmt.Sprintf("GitLab 实例策略禁止立即永久清除，仓库已移入延迟删除队列（%s）：%v", currentPath, err)
				return res, nil
			}
			return res, wrapGitLabDeleteAuthErr(fullPath, err)
		}

		// 二次清除受理后回查确认彻底消失。
		for i := 0; i < len(gitlabDeletePollBackoffs); i++ {
			if i > 0 {
				if err := sleepWithContext(ctx, gitlabDeletePollBackoffs[i-1]); err != nil {
					return res, err
				}
			}
			_, ok, err := getGitLabProject(ctx, client, ref, idURL)
			if err != nil {
				return res, wrapGitLabDeleteAuthErr(fullPath, err)
			}
			if !ok {
				res.Deleted = true
				res.PermanentlyRemoved = true
				res.Detail = "GitLab 仓库已完成两步永久清除"
				return res, nil
			}
		}
		res.Deleted = true
		res.ScheduledForDeletion = true
		res.Detail = "GitLab 已受理永久清除请求（202），后台异步清理进行中"
		return res, nil
	}

	res.Deleted = true
	res.ScheduledForDeletion = true
	res.Detail = "GitLab 已受理删除请求（202），后台异步清理进行中"
	return res, nil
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
