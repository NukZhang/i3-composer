package gitlab

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

const manifestPath = "src/.i3-export.json"

type commitAction struct {
	Action   string `json:"action"`
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

type fileSnapshot struct {
	Path    string
	Content string
	SHA256  string
}

func snapshot(files map[string]string) ([]fileSnapshot, error) {
	if len(files) == 0 {
		return nil, permanentError("SIT 交付源码为空")
	}
	contents := make([]fileSnapshot, 0, len(files)+1)
	manifest := make(map[string]string, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := "src/" + name
		if !fs.ValidPath(name) || name == "." || strings.EqualFold(file, manifestPath) || strings.ContainsAny(name, `\:`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, permanentError("SIT 交付源码路径无效")
		}
		for _, part := range strings.Split(name, "/") {
			if strings.EqualFold(strings.TrimRight(part, " ."), ".git") {
				return nil, permanentError("SIT 交付源码路径无效")
			}
		}
		content := files[name]
		digest := digestOf(content)
		manifest[file] = digest
		contents = append(contents, fileSnapshot{file, content, digest})
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return nil, errors.New("无法编码 SIT 源码清单")
	}
	value := string(manifestJSON)
	return append([]fileSnapshot{{manifestPath, value, digestOf(value)}}, contents...), nil
}

func digestOf(content string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(content))) }

// Export 把一个内容寻址制品提交到由 main 派生的专用分支。
func (c *Client) Export(ctx context.Context, ref string, files map[string]string) (string, error) {
	if !ownedRef.MatchString(ref) {
		return "", permanentError("GitLab SIT 分支名无效")
	}
	contents, err := snapshot(files)
	if err != nil {
		return "", err
	}
	if sha, err := c.exportedCommit(ctx, ref, contents); err != nil || sha != "" {
		return sha, err
	}

	// 所有文件和清单在同一个提交中创建。重试不会更新或覆盖已经存在的文件。
	actions := make([]commitAction, 0, len(contents))
	for _, file := range contents {
		actions = append(actions, commitAction{
			Action: "create", FilePath: file.Path, Content: base64.StdEncoding.EncodeToString([]byte(file.Content)), Encoding: "base64",
		})
	}
	body := struct {
		Branch        string         `json:"branch"`
		StartBranch   string         `json:"start_branch"`
		CommitMessage string         `json:"commit_message"`
		Actions       []commitAction `json:"actions"`
	}{ref, "main", "导出 i3 SIT 交付源码", actions}
	var commit struct {
		ID string `json:"id"`
	}
	_, createErr := c.request(ctx, http.MethodPost, "/repository/commits", nil, body, &commit)
	if createErr == nil && validHex(commit.ID, 40) {
		if err := c.verifySnapshot(ctx, commit.ID, contents); err != nil {
			return "", err
		}
		return commit.ID, nil
	}
	// 网络错误或并发写入也可能已经完成提交，按实际分支和文件内容收敛。
	if sha, err := c.exportedCommit(ctx, ref, contents); err != nil || sha != "" {
		return sha, reconciliationError(createErr, err)
	}
	if createErr == nil {
		createErr = errors.New("GitLab 未返回有效提交 SHA")
	}
	return "", fmt.Errorf("导出 GitLab SIT 源码失败: %w", createErr)
}

func (c *Client) exportedCommit(ctx context.Context, ref string, contents []fileSnapshot) (string, error) {
	var branch struct {
		Name   string `json:"name"`
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	_, err := c.request(ctx, http.MethodGet, "/repository/branches/"+url.PathEscape(ref), nil, nil, &branch)
	if errors.Is(err, statusError{http.StatusNotFound}) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("读取 GitLab SIT 分支失败: %w", err)
	}
	sha := branch.Commit.ID
	if branch.Name != ref || !validHex(sha, 40) {
		return "", errors.New("GitLab SIT 分支响应不完整")
	}
	if err := c.verifySnapshot(ctx, sha, contents); err != nil {
		return "", err
	}
	return sha, nil
}

func (c *Client) verifySnapshot(ctx context.Context, sha string, contents []fileSnapshot) error {
	q := url.Values{"ref": {sha}}
	for _, file := range contents {
		headers, err := c.request(ctx, http.MethodHead, "/repository/files/"+url.PathEscape(file.Path), q, nil, nil)
		if err != nil {
			return fmt.Errorf("核对 GitLab SIT 已导出源码失败: %w", err)
		}
		if headers.Get("X-Gitlab-Content-Sha256") != file.SHA256 || headers.Get("X-Gitlab-Last-Commit-Id") != sha {
			return permanentError("GitLab SIT 分支内容与交付源码不一致")
		}
	}
	return nil
}
