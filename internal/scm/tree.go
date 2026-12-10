package scm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// 仓库现状读取（005）：默认分支、分支 head、树与文件原文。
//
// 两家平台的形状差异收在这里：GitHub 的树一次递归返回并可能被平台截断，
// GitLab 一次一页、靠 X-Next-Page 翻页；文件原文一家是 base64 包一层、一家是裸字节。
// 归一化后只留「目录、文件数、样本路径、是否被截断」与「文件原文」，BFF 不必关心是哪家。

const (
	// TreeFileLimit 是单次现状读取的树条目上限。
	//
	// 上限的意义不是性能，而是「不撒谎」：超限时必须把 Truncated 标出来，
	// 让页面说「只读到上限」，而不是把看到的部分当成全部（FR-010 的同一口径）。
	TreeFileLimit = 2000

	// FileSizeLimit 是读单个文件原文的上限（1 MiB）。
	//
	// 超过就不读：这不是要读大文件，是为了识别技术栈与测试命令；
	// 把几十兆的二进制读进内存换不来任何判断。
	FileSizeLimit = 1 << 20

	// gitlabTreePageSize 是 GitLab 树分页的每页条数（平台上限 100）。
	gitlabTreePageSize = 100
)

// BranchHead 是分支的当前提交。Empty 的范围由查询接口约定。
type BranchHead struct {
	Commit string
	Empty  bool
}

// TreeResult 是一次树读取的结果。
type TreeResult struct {
	Dirs      []string // 顶层目录（带结尾的 /，便于页面与人对齐）
	Files     int      // 树里文件条目总数（被截断时是「读到的数量」，不声称是全部）
	Sample    []string // 前若干条完整路径样本，供核对
	Truncated bool     // 平台给了上限或我们读到上限
	Paths     []string // 全部文件路径（供上层识别 go.mod / package.json 等）
	// AllDirs 是全部目录（不带结尾斜杠），供上层抽「模块」用；
	// Dirs 只留顶层，那是页面要显示的粒度。
	AllDirs []string
}

// DefaultBranch 读仓库元信息里的默认分支。
//
// 为什么必须读而不是假设 main：GitLab 上的老仓库常用 master 或 develop，
// 按 i3 的假设去读会直接 404，而人会以为「这个仓库坏了」。
func DefaultBranch(ctx context.Context, client *http.Client, ref Ref) (string, error) {
	u, err := ref.repositoryURL()
	if err != nil {
		return "", err
	}
	meta, err := readRepositoryMetadata(ctx, client, ref, u)
	if err != nil {
		return "", err
	}
	if ref.Provider == "github" && meta.DefaultBranch == "" {
		return "", fmt.Errorf("仓库没有默认分支")
	}
	return meta.DefaultBranch, nil
}

type repositoryMetadata struct {
	ID            int64  `json:"id"`
	DefaultBranch string `json:"default_branch"`
	EmptyRepo     *bool  `json:"empty_repo"`
	FullName      string `json:"full_name"`
	Public        bool   `json:"public"`
	Private       bool   `json:"private"`
	Internal      bool   `json:"internal"`
}

func readRepositoryMetadata(ctx context.Context, client *http.Client, ref Ref, u string) (repositoryMetadata, error) {
	var meta *repositoryMetadata
	if err := ref.do(ctx, client, http.MethodGet, u, nil, &meta); err != nil {
		return repositoryMetadata{}, fmt.Errorf("读取仓库元信息：%w", err)
	}
	if meta == nil {
		return repositoryMetadata{}, fmt.Errorf("仓库元信息缺失")
	}
	if ref.Provider == gitcred.GiteeProvider {
		repo, err := NormalizeGiteeRepository(ref.Repo)
		if err != nil {
			return repositoryMetadata{}, err
		}
		if !meta.Public || meta.Private || meta.Internal || !strings.EqualFold(meta.FullName, repo) {
			return repositoryMetadata{}, fmt.Errorf("Gitee 未返回当前仓库明确公开的证据")
		}
	}
	return *meta, nil
}

// RepositoryBranchHead 供绑定与现状读取使用。Empty 需要整个仓库为空的证据，
// 因为单条分支的 404 也可能是凭据权限不足，或分支名写错。
func RepositoryBranchHead(ctx context.Context, client *http.Client, ref Ref, branch string) (string, BranchHead, error) {
	u, err := ref.repositoryURL()
	if err != nil {
		return "", BranchHead{}, err
	}
	meta, err := readRepositoryMetadata(ctx, client, ref, u)
	if err != nil {
		return "", BranchHead{}, err
	}
	if branch = strings.TrimSpace(branch); branch == "" {
		branch = meta.DefaultBranch
	}
	branchesURL := u + "/branches"
	if ref.Provider == "gitlab" {
		branchesURL = u + "/repository/branches"
	}
	var branchErr error
	if branch == "" {
		branchErr = fmt.Errorf("仓库没有默认分支")
	} else {
		commit, err := readRepositoryBranchCommit(ctx, client, ref, u, branchesURL, branch)
		if err == nil {
			if strings.TrimSpace(commit) == "" {
				return branch, BranchHead{}, fmt.Errorf("分支 %s 的 head 响应缺少提交", branch)
			}
			return branch, BranchHead{Commit: commit}, nil
		}
		branchErr = fmt.Errorf("读取分支 %s 的 head：%w", branch, err)
		// GitHub 的引用接口也会在空仓库返回 409。两种响应都要再查整个仓库。
		if !isNotFound(err) && !((ref.Provider == "github" || ref.Provider == gitcred.GiteeProvider) && hasHTTPStatus(err, http.StatusConflict)) {
			return branch, BranchHead{}, branchErr
		}
	}
	if ref.Provider == "gitlab" && meta.EmptyRepo != nil && !*meta.EmptyRepo {
		return branch, BranchHead{}, branchErr
	}
	// 查询第一页即可确认是否存在分支。此接口要求代码读取权限，项目元信息 200 不能替代它。
	var branches []struct{ Name string }
	if err := ref.do(ctx, client, http.MethodGet, branchesURL+"?per_page=1", nil, &branches); err != nil {
		return branch, BranchHead{}, fmt.Errorf("%v；核实仓库是否为空：%w", branchErr, err)
	}
	if branches == nil {
		return branch, BranchHead{}, fmt.Errorf("%w；缺少仓库分支列表", branchErr)
	}
	if len(branches) == 0 {
		if ref.Provider == gitcred.GiteeProvider {
			if err := confirmGiteeEmpty(ctx, client, ref, u); err != nil {
				return branch, BranchHead{}, fmt.Errorf("%v；%w", branchErr, err)
			}
		}
		return branch, BranchHead{Empty: true}, nil
	}
	return branch, BranchHead{}, branchErr
}

func readRepositoryBranchCommit(ctx context.Context, client *http.Client, ref Ref, u, branchesURL, branch string) (string, error) {
	if ref.Provider == "github" {
		return gitHubBranchCommit(ctx, client, ref, u, branch)
	}
	if ref.Provider == gitcred.GiteeProvider {
		return giteeBranchCommit(ctx, client, ref, branchesURL, branch)
	}
	// GitLab 的提交列表也接受 tag 和提交范围。绑定只允许实际存在的分支。
	var out struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	err := ref.do(ctx, client, http.MethodGet, branchesURL+"/"+url.PathEscape(branch), nil, &out)
	return out.Commit.ID, err
}

func gitHubBranchCommit(ctx context.Context, client *http.Client, ref Ref, u, branch string) (string, error) {
	raw, _, err := ref.doRaw(ctx, client, http.MethodGet, u+"/git/ref/heads/"+url.PathEscape(branch), nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := jsonUnmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("解析分支 head：%w", err)
	}
	return out.Object.SHA, nil
}

// BranchHeadAt 保留交付评审的查询约定：分支 404 表示该分支没有可用的 head。
// 这个约定不能用于判定整个仓库为空，绑定和现状读取用 RepositoryBranchHead。
func BranchHeadAt(ctx context.Context, client *http.Client, ref Ref, branch string) (BranchHead, error) {
	base, err := ref.apiBase()
	if err != nil {
		return BranchHead{}, err
	}
	if branch = strings.TrimSpace(branch); branch == "" {
		return BranchHead{}, fmt.Errorf("读取分支 head 需要分支名")
	}
	switch ref.Provider {
	case "github":
		commit, err := gitHubBranchCommit(ctx, client, ref, base+"/repos/"+strings.Trim(ref.Repo, "/"), branch)
		if err != nil {
			if isNotFound(err) {
				return BranchHead{Empty: true}, nil
			}
			return BranchHead{}, fmt.Errorf("读取分支 %s 的 head：%w", branch, err)
		}
		return BranchHead{Commit: commit, Empty: commit == ""}, nil
	case "gitlab":
		var out []struct {
			ID string `json:"id"`
		}
		u := base + "/projects/" + url.PathEscape(ref.Repo) + "/repository/commits?ref_name=" +
			url.QueryEscape(branch) + "&per_page=1"
		err := ref.do(ctx, client, http.MethodGet, u, nil, &out)
		if err != nil {
			if isNotFound(err) {
				return BranchHead{Empty: true}, nil
			}
			return BranchHead{}, fmt.Errorf("读取分支 %s 的 head：%w", branch, err)
		}
		if len(out) == 0 || out[0].ID == "" {
			return BranchHead{Empty: true}, nil
		}
		return BranchHead{Commit: out[0].ID}, nil
	}
	return BranchHead{}, fmt.Errorf("不支持的提供方 %q", ref.Provider)
}

// Tree 读一遍树。depth 只影响 GitLab 的递归方式，界面只关心结果。
func Tree(ctx context.Context, client *http.Client, ref Ref, branch string) (TreeResult, error) {
	base, err := ref.apiBase()
	if err != nil {
		return TreeResult{}, err
	}
	switch ref.Provider {
	case "github":
		return treeGitHub(ctx, client, ref, base, branch)
	case "gitlab":
		return treeGitLab(ctx, client, ref, base, branch)
	case gitcred.GiteeProvider:
		return giteeTree(ctx, client, ref, branch)
	}
	return TreeResult{}, fmt.Errorf("不支持的提供方 %q", ref.Provider)
}

func treeGitHub(ctx context.Context, client *http.Client, ref Ref, base, branch string) (TreeResult, error) {
	u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/git/trees/" + url.PathEscape(branch) + "?recursive=1"
	var out recursiveTree
	if err := ref.do(ctx, client, http.MethodGet, u, nil, &out); err != nil {
		return TreeResult{}, fmt.Errorf("读取仓库树：%w", err)
	}
	return summarizeRecursiveTree(out), nil
}

type recursiveTree struct {
	Tree []struct {
		Path string `json:"path"`
		Type string `json:"type"` // blob | tree | commit
	} `json:"tree"`
	Truncated *bool `json:"truncated"`
}

func summarizeRecursiveTree(out recursiveTree) TreeResult {
	paths := make([]string, 0, len(out.Tree))
	dirs := map[string]bool{}
	for _, e := range out.Tree {
		switch e.Type {
		case "blob":
			paths = append(paths, e.Path)
		case "tree":
			dirs[e.Path+"/"] = true
		}
	}
	allDirs := make([]string, 0, len(dirs))
	for d := range dirs {
		allDirs = append(allDirs, d)
	}
	// 顶层目录只取第一段：GitHub 的 tree 条目带完整路径，页面要的是「有哪些一级目录」。
	top := map[string]bool{}
	for d := range dirs {
		if i := strings.Index(strings.TrimSuffix(d, "/"), "/"); i > 0 {
			top[strings.TrimSuffix(d, "/")[:i+1]] = true
		} else {
			top[d] = true
		}
	}
	truncated := out.Truncated != nil && *out.Truncated
	if len(paths) > TreeFileLimit {
		paths = paths[:TreeFileLimit]
		truncated = true
	}
	tr := finishTree(paths, top, truncated)
	tr.AllDirs = allDirs
	return tr
}

func treeGitLab(ctx context.Context, client *http.Client, ref Ref, base, branch string) (TreeResult, error) {
	paths := make([]string, 0, TreeFileLimit)
	allDirs := make([]string, 0, 64)
	top := map[string]bool{}
	truncated := false
	for page := 1; ; page++ {
		u := base + "/projects/" + url.PathEscape(ref.Repo) + "/repository/tree?recursive=true&per_page=" +
			fmt.Sprint(gitlabTreePageSize) + "&page=" + fmt.Sprint(page) + "&ref=" + url.QueryEscape(branch)
		raw, hdr, err := ref.doRaw(ctx, client, http.MethodGet, u, nil)
		if err != nil {
			return TreeResult{}, fmt.Errorf("读取仓库树：%w", err)
		}
		var entries []struct {
			Path string `json:"path"`
			Type string `json:"type"` // blob | tree
		}
		if err := jsonUnmarshal(raw, &entries); err != nil {
			return TreeResult{}, fmt.Errorf("解析仓库树：%w", err)
		}
		for _, e := range entries {
			if e.Type == "blob" {
				paths = append(paths, e.Path)
				continue
			}
			allDirs = append(allDirs, e.Path+"/")
			// Dirs 只记顶层：页面显示「有哪些一级目录」，模块判断用 AllDirs。
			if !strings.Contains(strings.TrimSuffix(e.Path, "/"), "/") {
				top[e.Path+"/"] = true
			}
		}
		if len(paths) > TreeFileLimit {
			paths = paths[:TreeFileLimit]
			truncated = true
			break
		}
		// 没有下一页就是读完了。头为空与头为 "0" 都表示没有下一页。
		next := strings.TrimSpace(hdr.Get("X-Next-Page"))
		if next == "" || next == "0" {
			break
		}
		// 页数保护：平台若给出异常的下一页（自建实例的代理改写了头），不能在循环里打转。
		if page > 200 {
			truncated = true
			break
		}
	}
	tr := finishTree(paths, top, truncated)
	tr.AllDirs = allDirs
	return tr, nil
}

// finishTree 统一排序与采样，保证同样的仓库两次读取得到同样的结论。
func finishTree(paths []string, top map[string]bool, truncated bool) TreeResult {
	sort.Strings(paths)
	dirs := make([]string, 0, len(top))
	for d := range top {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	sample := paths
	if len(sample) > 20 {
		sample = sample[:20]
	}
	return TreeResult{Dirs: dirs, Files: len(paths), Sample: sample, Truncated: truncated, Paths: paths}
}

// File 读一个文件的原文。
//
// GitHub 用 contents 接口（响应带 base64），GitLab 用 files/<path>/raw（裸字节）；
// 两家都走 doRaw，因为我们要的是字节而不是解析好的结构。
func File(ctx context.Context, client *http.Client, ref Ref, commit, path string) ([]byte, error) {
	base, err := ref.apiBase()
	if err != nil {
		return nil, err
	}
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" {
		return nil, fmt.Errorf("读取文件需要路径")
	}
	var raw []byte
	switch ref.Provider {
	case "github":
		u := base + "/repos/" + strings.Trim(ref.Repo, "/") + "/contents/" + escapePath(path) +
			"?ref=" + url.QueryEscape(commit)
		var err error
		raw, _, err = ref.doRaw(ctx, client, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("读取文件 %s：%w", path, err)
		}
		var out struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		if err := jsonUnmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("解析文件 %s：%w", path, err)
		}
		if out.Encoding != "base64" {
			return nil, fmt.Errorf("文件 %s 的编码是 %q，只支持 base64", path, out.Encoding)
		}
		raw, err = base64Decode(out.Content)
		if err != nil {
			return nil, fmt.Errorf("解码文件 %s：%w", path, err)
		}
	case "gitlab":
		u := base + "/projects/" + url.PathEscape(ref.Repo) + "/repository/files/" +
			url.PathEscape(path) + "/raw?ref=" + url.QueryEscape(commit)
		var err error
		// doRaw 已经带了 1 MiB 上限；这里再判一次是为了给「文件过大」一个可读原因。
		raw, _, err = ref.doRaw(ctx, client, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("读取文件 %s：%w", path, err)
		}
		return raw, nil
	case gitcred.GiteeProvider:
		return giteeFile(ctx, client, ref, commit, path)
	default:
		return nil, fmt.Errorf("不支持的提供方 %q", ref.Provider)
	}
	return raw, nil
}

// escapePath 把文件路径逐段转义：斜杠要保留，段内的空格与特殊字符要编码。
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}
