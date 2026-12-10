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
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// Git 仓库访问（#229）。
//
// 支持 GitHub 与 GitLab：项目可绑定一个仓库，把一组代码文件提交到指定分支，
// 或先验证仓库可访问、凭据有权限。Gitee 提交由明确授权的任务入口传入锁定的基线。
// 凭据由 internal/gitcred 解密后传入，这里不落盘。

// Ref 是一次仓库访问需要的上下文。
type Ref struct {
	Provider string // github | gitlab
	BaseURL  string // GitLab 实例地址；GitHub 置空走 api.github.com
	Repo     string // GitHub: owner/name；GitLab: project path 或数字 ID
	Token    string
}

// CommitRequest 是把一组文件提交到分支。
type CommitRequest struct {
	Ref
	Branch  string
	Message string
	Files   map[string]string
	// ForkFrom 在 Branch 还不存在时指定从哪条分支起头。
	//
	// 自动评审把交付推到新分支 i3/<unit>/<commit> 时用它：否则第一次交付会因为
	// 「分支不存在」失败。GitHub 没有「从 A 推一个新分支」的快捷接口，只能先取
	// 目标分支头部、以它为父提交建新提交、再创建引用；GitLab 用 start_branch 一次完成。
	ForkFrom string
	// ReplaceAll 为 true 时（仅用于 i3 托管的一单元一仓镜像同步），
	// 自动清理远端分支上已不在本次 Files 集合中的历史残留文件（保留 .gitlab-ci.yml 等仓库根配置），
	// 避免历史版本删除或切换技术栈后的旧文件（如脚手架 go.mod/main.go）一直残留在仓库中。
	ReplaceAll bool

	// Gitee 使用绑定时确认的仓库身份，以及写入前落链的父提交和日期。
	GiteeRepoID int64
	BaseSHA     string
	CommitDate  string
	OperationID string
	VerifiedSHA string
	AttemptSHA  string
	ClaimPush   func(context.Context, string) error
}

func (r Ref) apiBase() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(r.BaseURL), "/")
	switch r.Provider {
	case "github":
		if base == "" {
			return "https://api.github.com", nil
		}
		return base, nil
	case "gitlab":
		if base == "" {
			return "", fmt.Errorf("GitLab 需要填写实例地址")
		}
		return base + "/api/v4", nil
	case gitcred.GiteeProvider:
		return gitcred.APIBase(r.Provider, base)
	default:
		return "", fmt.Errorf("不支持的提供方 %q", r.Provider)
	}
}

func httpClient(c *http.Client) *http.Client {
	if c == nil {
		// 单元工程+原型+specs 批量提交时文件较多（40+ 文件含交互原型），15s 易在远端 GitLab 写对象期间超时。
		return &http.Client{Timeout: 60 * time.Second}
	}
	return c
}

const responseBodyLimit = 1 << 20

type httpStatusError struct {
	status  int
	message string
}

func (e *httpStatusError) Error() string { return e.message }

func (r Ref) do(ctx context.Context, client *http.Client, method, u string, body any, out any) error {
	if r.Provider == gitcred.GiteeProvider {
		raw, _, err := r.doRaw(ctx, client, method, u, body)
		if err != nil || out == nil {
			return err
		}
		if err := jsonUnmarshal(raw, out); err != nil {
			return errors.New("Gitee 响应格式无法核对")
		}
		return nil
	}
	resp, err := r.request(ctx, client, method, u, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, responseBodyLimit))
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// GitLab 的下一页页码在 X-Next-Page 响应头里，读取文件原文则需要未经 JSON 解码的响应字节。
func (r Ref) doRaw(ctx context.Context, client *http.Client, method, u string, body any) ([]byte, http.Header, error) {
	return r.doRawLimit(ctx, client, method, u, body, responseBodyLimit)
}

func (r Ref) doRawLimit(ctx context.Context, client *http.Client, method, u string, body any, limit int64) ([]byte, http.Header, error) {
	resp, err := r.request(ctx, client, method, u, body)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	// 仓库文件的比对需要完整内容。多读一个字节用于区分刚好达到上限和被截断。
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if r.Provider == gitcred.GiteeProvider {
			return nil, nil, fmt.Errorf("Gitee 响应读取失败")
		}
		return nil, nil, fmt.Errorf("%s %s：读取响应失败：%w", method, u, err)
	}
	if int64(len(raw)) > limit {
		return nil, nil, fmt.Errorf("%s %s：响应体超过 %d MiB", method, u, limit>>20)
	}
	return raw, resp.Header, nil
}

func (r Ref) request(ctx context.Context, client *http.Client, method, u string, body any) (*http.Response, error) {
	if r.Provider == gitcred.GiteeProvider {
		if method != http.MethodGet || body != nil {
			return nil, gitcred.ErrGiteeReadOnly
		}
		resp, err := gitcred.GiteeGET(ctx, client, u, r.Token)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, &httpStatusError{resp.StatusCode, fmt.Sprintf("Gitee 仓库读取失败（HTTP %d）", resp.StatusCode)}
		}
		return resp, nil
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	switch r.Provider {
	case "github":
		req.Header.Set("Authorization", "Bearer "+r.Token)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	case "gitlab":
		req.Header.Set("PRIVATE-TOKEN", r.Token)
	}
	resp, err := httpClient(client).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, responseBodyLimit))
		return nil, &httpStatusError{resp.StatusCode, fmt.Sprintf("%s %s：HTTP %d %s", method, u, resp.StatusCode, bytes.TrimSpace(raw))}
	}
	return resp, nil
}

// TestRepo 验证仓库可访问且凭据有权限。
func TestRepo(ctx context.Context, client *http.Client, ref Ref) error {
	if ref.Provider == gitcred.GiteeProvider {
		_, _, err := RepositoryBranchHead(ctx, client, ref, "")
		return err
	}
	u, err := ref.repositoryURL()
	if err != nil {
		return err
	}
	var out map[string]any
	return ref.do(ctx, client, http.MethodGet, u, nil, &out)
}

func (r Ref) repositoryURL() (string, error) {
	base, err := r.apiBase()
	if err != nil {
		return "", err
	}
	if r.Provider == "github" {
		return base + "/repos/" + strings.Trim(r.Repo, "/"), nil
	}
	if r.Provider == gitcred.GiteeProvider {
		repo, err := NormalizeGiteeRepository(r.Repo)
		if err != nil {
			return "", err
		}
		return base + "/repos/" + escapePath(repo), nil
	}
	return base + "/projects/" + url.PathEscape(r.Repo), nil
}

// Commit 把文件提交到分支，返回新提交的 SHA。
func Commit(ctx context.Context, client *http.Client, req CommitRequest) (string, error) {
	if req.Provider == gitcred.GiteeProvider && req.GiteeRepoID == 0 {
		return "", gitcred.ErrGiteeReadOnly
	}
	if len(req.Files) == 0 {
		return "", fmt.Errorf("没有要提交的文件")
	}
	if strings.TrimSpace(req.Branch) == "" {
		return "", fmt.Errorf("请指定目标分支")
	}
	if strings.TrimSpace(req.Message) == "" {
		return "", fmt.Errorf("请填写提交说明")
	}
	switch req.Provider {
	case "github":
		return commitGitHub(ctx, client, req)
	case "gitlab":
		return commitGitLab(ctx, client, req)
	case gitcred.GiteeProvider:
		return commitGitee(ctx, client, req)
	default:
		return "", fmt.Errorf("不支持的提供方 %q", req.Provider)
	}
}

// sortedPaths 让提交内容确定：测试与对账都依赖同一顺序。
func sortedPaths(files map[string]string) []string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

func commitGitHub(ctx context.Context, client *http.Client, req CommitRequest) (string, error) {
	base, err := req.apiBase()
	if err != nil {
		return "", err
	}
	repo := strings.Trim(req.Repo, "/")

	// 1) 当前分支顶端的提交与树。
	//
	// 分支还不存在时（第一次交付到 i3/<unit>/<commit>），从 ForkFrom fork：
	// GitHub 上没有「从 A 分支推一个新分支」的快捷接口，只能先取目标分支的头部提交，
	// 再以它为父提交建新提交，最后创建引用。这一步不改目标分支本身。
	start := req.Branch
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := req.do(ctx, client, http.MethodGet, base+"/repos/"+repo+"/git/ref/heads/"+url.PathEscape(req.Branch), nil, &ref); err != nil {
		if strings.Contains(err.Error(), "HTTP 404") && strings.TrimSpace(req.ForkFrom) != "" {
			start = req.ForkFrom
			if err := req.do(ctx, client, http.MethodGet, base+"/repos/"+repo+"/git/ref/heads/"+url.PathEscape(start), nil, &ref); err != nil {
				return "", fmt.Errorf("读取分支 %s：%w", start, err)
			}
		} else {
			return "", fmt.Errorf("读取分支 %s：%w", req.Branch, err)
		}
	}
	if ref.Object.SHA == "" {
		return "", fmt.Errorf("分支 %s 没有提交", start)
	}
	var commit struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := req.do(ctx, client, http.MethodGet, base+"/repos/"+repo+"/git/commits/"+ref.Object.SHA, nil, &commit); err != nil {
		return "", err
	}

	// 2) 每个文件建 blob。
	type treeEntry struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	}
	entries := make([]treeEntry, 0, len(req.Files))
	for _, path := range sortedPaths(req.Files) {
		var blob struct {
			SHA string `json:"sha"`
		}
		if err := req.do(ctx, client, http.MethodPost, base+"/repos/"+repo+"/git/blobs",
			map[string]any{"content": req.Files[path], "encoding": "utf-8"}, &blob); err != nil {
			return "", fmt.Errorf("写入文件 %s：%w", path, err)
		}
		entries = append(entries, treeEntry{Path: path, Mode: "100644", Type: "blob", SHA: blob.SHA})
	}

	// 3) 新树。
	var tree struct {
		SHA string `json:"sha"`
	}
	if err := req.do(ctx, client, http.MethodPost, base+"/repos/"+repo+"/git/trees",
		map[string]any{"base_tree": commit.Tree.SHA, "tree": entries}, &tree); err != nil {
		return "", err
	}

	// 4) 新提交。
	var created struct {
		SHA string `json:"sha"`
	}
	if err := req.do(ctx, client, http.MethodPost, base+"/repos/"+repo+"/git/commits",
		map[string]any{"message": req.Message, "tree": tree.SHA, "parents": []string{ref.Object.SHA}}, &created); err != nil {
		return "", err
	}

	// 5) 推进分支。新分支用 POST 创建引用，已存在的分支用 PATCH 移动——
	//    GitHub 对不存在的引用 PATCH 返回 422，对已存在的引用 POST 返回 422。
	if start == req.Branch {
		if err := req.do(ctx, client, http.MethodPatch, base+"/repos/"+repo+"/git/refs/heads/"+url.PathEscape(req.Branch),
			map[string]any{"sha": created.SHA}, nil); err != nil {
			return "", err
		}
		return created.SHA, nil
	}
	if err := req.do(ctx, client, http.MethodPost, base+"/repos/"+repo+"/git/refs",
		map[string]any{"ref": "refs/heads/" + req.Branch, "sha": created.SHA}, nil); err != nil {
		return "", err
	}
	return created.SHA, nil
}

func commitGitLab(ctx context.Context, client *http.Client, req CommitRequest) (string, error) {
	base, err := req.apiBase()
	if err != nil {
		return "", err
	}
	// GitLab Commits API 要求对不存在的文件使用 action=create、已存在的使用 action=update；
	// 并且仅当目标分支尚不存在时才可传 start_branch，否则 GitLab 会报「Branch already exists」。
	existing, branchExists, err := gitlabBranchFileSet(ctx, client, req.Ref, req.Branch)
	if err != nil {
		return "", err
	}
	startBranch := ""
	if !branchExists {
		if from := strings.TrimSpace(req.ForkFrom); from != "" {
			baseFiles, _, err := gitlabBranchFileSet(ctx, client, req.Ref, from)
			if err != nil {
				return "", err
			}
			existing = baseFiles
			startBranch = from
		}
	}
	actions := make([]map[string]any, 0, len(req.Files))
	for _, path := range sortedPaths(req.Files) {
		action := "create"
		if existing[path] {
			action = "update"
		}
		actions = append(actions, map[string]any{
			"action": action, "file_path": path, "content": req.Files[path],
		})
	}
	if req.ReplaceAll {
		stale := make([]string, 0)
		for path := range existing {
			if _, keep := req.Files[path]; !keep && !isProtectedRepoConfig(path) {
				stale = append(stale, path)
			}
		}
		sort.Strings(stale)
		for _, path := range stale {
			actions = append(actions, map[string]any{
				"action": "delete", "file_path": path,
			})
		}
	}
	body := map[string]any{
		"branch": req.Branch, "commit_message": req.Message, "actions": actions,
	}
	if startBranch != "" {
		// GitLab 用 start_branch 一次完成「从目标分支开交付分支 + 首次提交」；
		// 写 start_sha 会在目标分支之后又推进时产生冲突，所以只给分支名。
		body["start_branch"] = startBranch
	}
	var out struct {
		ID string `json:"id"`
	}
	u := base + "/projects/" + url.PathEscape(req.Repo) + "/repository/commits"
	if err := req.do(ctx, client, http.MethodPost, u, body, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// isProtectedRepoConfig 保护仓库根目录的 CI/Git 配置文件，托管镜像清理历史残留文件时不误删它们。
func isProtectedRepoConfig(p string) bool {
	switch strings.TrimPrefix(strings.TrimSpace(p), "/") {
	case ".gitlab-ci.yml", ".gitignore", ".gitattributes":
		return true
	default:
		return false
	}
}
