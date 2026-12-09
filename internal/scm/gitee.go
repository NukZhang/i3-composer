package scm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

var giteeGitSHA = regexp.MustCompile(`^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{64})$`)

// NormalizeGiteeRepository 只提取仓库身份，外发地址由固定的 API 根生成。
func NormalizeGiteeRepository(repo string) (string, error) {
	invalid := errors.New("Gitee 仓库请填写 owner/repo 或 https://gitee.com/owner/repo.git")
	repo = strings.TrimSpace(repo)
	if strings.Contains(repo, "://") {
		u, err := url.Parse(repo)
		if err != nil || u.Scheme != "https" || u.Host != "gitee.com" || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || strings.ContainsAny(repo, "#%") {
			return "", invalid
		}
		repo = strings.TrimPrefix(u.Path, "/")
		repo = strings.TrimSuffix(repo, ".git")
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || owner == "." || owner == ".." || name == "." || name == ".." ||
		strings.Contains(name, "/") || strings.ContainsAny(repo, `\%?#:@`) ||
		strings.ContainsFunc(repo, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", invalid
	}
	return repo, nil
}

func giteeBranchCommit(ctx context.Context, client *http.Client, ref Ref, branchesURL, branch string) (string, error) {
	if branch == "." || !fs.ValidPath(branch) || strings.Contains(branch, "\\") {
		return "", errors.New("Gitee 分支名无效")
	}
	var out struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := ref.do(ctx, client, http.MethodGet, branchesURL+"/"+url.PathEscape(branch), nil, &out); err != nil {
		return "", err
	}
	if out.Name != branch || !giteeGitSHA.MatchString(out.Commit.SHA) {
		return "", errors.New("Gitee 未返回指定分支的有效提交")
	}
	return out.Commit.SHA, nil
}

// 没有分支的仓库仍可能保留标签或提交。只有各读取接口都返回明确的空列表才认空。
func confirmGiteeEmpty(ctx context.Context, client *http.Client, ref Ref, base string) error {
	for _, collection := range []struct{ path, name string }{{"tags", "标签"}, {"commits", "提交"}} {
		var entries []json.RawMessage
		if err := ref.do(ctx, client, http.MethodGet, base+"/"+collection.path+"?per_page=1", nil, &entries); err != nil {
			return fmt.Errorf("判不了仓库是否为空，读取 Gitee %s失败：%w", collection.name, err)
		}
		if entries == nil {
			return fmt.Errorf("判不了仓库是否为空，缺少 Gitee %s列表", collection.name)
		}
		if len(entries) > 0 {
			return fmt.Errorf("Gitee 仓库仍返回%s，无法确认指定分支的提交", collection.name)
		}
	}
	return nil
}

// VerifyGiteePublicRepository 在记录现状前复核仓库身份与公开状态。
func VerifyGiteePublicRepository(ctx context.Context, client *http.Client, ref Ref) error {
	if ref.Provider != gitcred.GiteeProvider {
		return gitcred.ErrGiteeReadOnly
	}
	base, err := ref.repositoryURL()
	if err != nil {
		return err
	}
	_, err = readRepositoryMetadata(ctx, client, ref, base)
	return err
}

func giteeTree(ctx context.Context, client *http.Client, ref Ref, commit string) (TreeResult, error) {
	if !giteeGitSHA.MatchString(commit) {
		return TreeResult{}, errors.New("读取 Gitee 仓库树需要完整提交 SHA")
	}
	base, err := ref.repositoryURL()
	if err != nil {
		return TreeResult{}, err
	}
	// 已认证的令牌也可能可读私有仓库。读取树之前重新确认公开。
	if _, err := readRepositoryMetadata(ctx, client, ref, base); err != nil {
		return TreeResult{}, err
	}
	// 每项还携带 API 链接和 SHA，树的传输体上限不能按原文件的大小估算。
	raw, _, err := ref.doRawLimit(ctx, client, http.MethodGet, base+"/git/trees/"+commit+"?recursive=1", nil, 4<<20)
	if err != nil {
		return TreeResult{}, err
	}
	var out recursiveTree
	if jsonUnmarshal(raw, &out) != nil || out.Tree == nil || out.Truncated == nil || (*out.Truncated && len(out.Tree) == 0) {
		return TreeResult{}, errors.New("判不了 Gitee 仓库树：缺少树内容或完整性证据")
	}
	for _, entry := range out.Tree {
		if entry.Path == "." || !fs.ValidPath(entry.Path) ||
			(entry.Type != "tree" && entry.Type != "blob" && entry.Type != "commit") {
			return TreeResult{}, errors.New("Gitee 仓库树包含无法识别的条目")
		}
	}
	return summarizeRecursiveTree(out), nil
}

func giteeFile(ctx context.Context, client *http.Client, ref Ref, commit, path string) ([]byte, error) {
	if !giteeGitSHA.MatchString(commit) || path == "." || !fs.ValidPath(path) || strings.Contains(path, "\\") {
		return nil, errors.New("读取 Gitee 文件需要有效路径和完整提交 SHA")
	}
	base, err := ref.repositoryURL()
	if err != nil {
		return nil, err
	}
	if _, err := readRepositoryMetadata(ctx, client, ref, base); err != nil {
		return nil, err
	}
	u := base + "/contents/" + escapePath(path) + "?ref=" + commit
	var out struct {
		Type     string  `json:"type"`
		Encoding string  `json:"encoding"`
		Content  *string `json:"content"`
	}
	// JSON 中的 base64 包装会扩大传输体，原文件仍按现有 1 MiB 上限判定。
	raw, _, err := ref.doRawLimit(ctx, client, http.MethodGet, u, nil, 2<<20)
	if err != nil {
		return nil, err
	}
	if jsonUnmarshal(raw, &out) != nil || out.Type != "file" || out.Encoding != "base64" || out.Content == nil {
		return nil, errors.New("Gitee 未返回可解码的文件内容")
	}
	decoded, err := base64Decode(*out.Content)
	if err != nil || len(decoded) > FileSizeLimit {
		return nil, errors.New("Gitee 文件内容无法解码或超过 1 MiB")
	}
	return decoded, nil
}
