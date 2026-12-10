package scm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

var (
	ErrGiteeCommitPermission = errors.New("Gitee 未授权仓库或任务分支写入，请核对绑定凭据和分支保护")
	ErrGiteeCommitConflict   = errors.New("Gitee 任务分支与已核对基线不一致，请核对分支后重新准备基线")
	ErrGiteeCommitUnknown    = errors.New("Gitee 提交结果暂时无法确认。原键用于回读，确认旧操作已停止并核对远端未写入后才能用新键提交")
	giteeTaskBranchPattern   = regexp.MustCompile(`^i3/[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	giteeGitLogin            = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	giteeSHA1                = regexp.MustCompile(`^[a-f0-9]{40}$`)
	giteeOperationID         = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func GiteeTaskBranch(branch string) bool {
	if len(branch) > 180 || !giteeTaskBranchPattern.MatchString(branch) || strings.Contains(branch, "..") {
		return false
	}
	for name := range strings.SplitSeq(branch, "/") {
		if strings.HasSuffix(name, ".") || strings.HasSuffix(strings.ToLower(name), ".lock") {
			return false
		}
	}
	return true
}

func GiteeCommitPath(path string) bool {
	if path == "." || !fs.ValidPath(path) || strings.Contains(path, "\\") || strings.ContainsFunc(path, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if strings.EqualFold(strings.TrimRight(part, ". "), ".git") {
			return false
		}
	}
	return true
}

func commitGitee(ctx context.Context, client *http.Client, req CommitRequest) (string, error) {
	if req.ClaimPush == nil || !giteeOperationID.MatchString(req.OperationID) {
		return "", ErrGiteeCommitPermission
	}
	return commitGiteeWithGit(ctx, client, req, openGiteeGit)
}

func commitGiteeWithGit(ctx context.Context, client *http.Client, req CommitRequest, open giteeGitOpener) (string, error) {
	if req.GiteeRepoID <= 0 || !GiteeTaskBranch(req.Branch) || !giteeSHA1.MatchString(req.BaseSHA) ||
		req.ForkFrom == "" || strings.ContainsRune(req.Message, 0) {
		return "", errors.New("Gitee 提交需要获授权的任务分支和完整的父提交 SHA")
	}
	if req.VerifiedSHA == "" && req.AttemptSHA == "" {
		if _, err := time.Parse(time.RFC3339, req.CommitDate); err != nil {
			return "", errors.New("Gitee 缺少可复用的提交登记时间")
		}
	}
	for path := range req.Files {
		if !GiteeCommitPath(path) {
			return "", errors.New("Gitee 提交包含无效的文件路径")
		}
	}
	repoURL, err := req.repositoryURL()
	if err != nil {
		return "", err
	}
	readMeta := func(ctx context.Context) (repositoryMetadata, error) {
		meta, err := readRepositoryMetadata(ctx, client, req.Ref, repoURL)
		if hasHTTPStatus(err, 401) || hasHTTPStatus(err, 403) || hasHTTPStatus(err, 404) {
			return repositoryMetadata{}, ErrGiteeCommitPermission
		}
		if err != nil {
			return repositoryMetadata{}, err
		}
		if meta.ID != req.GiteeRepoID || meta.DefaultBranch == "" || meta.DefaultBranch == req.Branch {
			return repositoryMetadata{}, ErrGiteeCommitPermission
		}
		return meta, nil
	}
	meta, err := readMeta(ctx)
	if err != nil {
		return "", err
	}
	var account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	err = req.do(ctx, client, http.MethodGet, gitcred.GiteeAPIBase+"/user", nil, &account)
	if hasHTTPStatus(err, 401) || hasHTTPStatus(err, 403) || hasHTTPStatus(err, 404) {
		return "", ErrGiteeCommitPermission
	}
	if err != nil {
		return "", err
	}
	if account.ID <= 0 || !giteeGitLogin.MatchString(account.Login) {
		return "", ErrGiteeCommitPermission
	}
	git, closeGit, err := open(ctx, "https://gitee.com/"+strings.TrimPrefix(repoURL, gitcred.GiteeAPIBase+"/repos/")+".git", account.Login, req.Token)
	if err != nil {
		return "", err
	}
	defer closeGit()
	target := "refs/heads/" + req.Branch
	head, err := git.head(ctx, target, meta.DefaultBranch)
	if err != nil {
		return "", err
	}
	// 从基线分支派生时只接受新引用。复用分支须将该任务分支绑定并读取为基线。
	var expect string
	if req.ForkFrom == req.Branch {
		expect = req.BaseSHA
	}
	candidate := req.VerifiedSHA
	var pushErr error
	if candidate != "" {
		// 已证实的操作只回读。任务分支由人删除或移动后，重复请求不能复建或重写。
		if !giteeSHA1.MatchString(candidate) || head != candidate {
			return "", ErrGiteeCommitConflict
		}
	} else if req.AttemptSHA != "" {
		candidate = req.AttemptSHA
		if !giteeSHA1.MatchString(candidate) || head == expect {
			return "", ErrGiteeCommitUnknown
		}
		if head != candidate {
			return "", ErrGiteeCommitConflict
		}
	} else {
		if head != expect {
			return "", ErrGiteeCommitConflict
		}
		candidate, err = git.candidate(ctx, req)
		if err != nil {
			return "", err
		}
		meta, err := readMeta(ctx)
		if err != nil {
			return "", err
		}
		current, err := git.head(ctx, target, meta.DefaultBranch)
		if err != nil {
			return "", err
		}
		if current != expect {
			return "", ErrGiteeCommitConflict
		}
		// dry-run 验证同一 Git HTTPS 写端点的权限，且不会更新任何引用。
		if _, err := git.run(ctx, "", "push", "--dry-run", "--porcelain", "--no-follow-tags",
			"--force-with-lease="+target+":"+expect, "--", git.remote, candidate+":"+target); err != nil {
			if errors.Is(err, ErrGiteeCommitPermission) {
				return "", err
			}
			head, readErr := git.head(ctx, target, meta.DefaultBranch)
			if readErr == nil && head != expect {
				return "", ErrGiteeCommitConflict
			}
			return "", ErrGiteeCommitUnknown
		}
		if req.ClaimPush != nil {
			if err := req.ClaimPush(ctx, candidate); err != nil {
				return "", err
			}
		}
		// 复用时候选的唯一父提交就是 expect，首次创建时 expect 为空。
		_, pushErr = git.run(ctx, "", "push", "--porcelain", "--no-follow-tags",
			"--force-with-lease="+target+":"+expect, "--", git.remote, candidate+":"+target)
	}

	// push 开始后，即使调用方取消，也保留一个有上限的只读窗口来核对远端结果。
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	meta, err = readMeta(readCtx)
	if err != nil {
		return "", ErrGiteeCommitUnknown
	}
	head, err = git.head(readCtx, target, meta.DefaultBranch)
	if err != nil {
		return "", ErrGiteeCommitUnknown
	}
	if head != candidate {
		switch {
		case errors.Is(pushErr, ErrGiteeCommitPermission):
			return "", ErrGiteeCommitPermission
		case head != expect:
			return "", ErrGiteeCommitConflict
		default:
			return "", ErrGiteeCommitUnknown
		}
	}
	var observed struct {
		SHA     string `json:"sha"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := req.do(readCtx, client, http.MethodGet, repoURL+"/commits/"+candidate, nil, &observed); err != nil ||
		observed.SHA != candidate || len(observed.Parents) != 1 || observed.Parents[0].SHA != req.BaseSHA {
		return "", ErrGiteeCommitUnknown
	}
	head, err = git.head(readCtx, target, meta.DefaultBranch)
	if err != nil {
		return "", ErrGiteeCommitUnknown
	}
	if head != candidate {
		return "", ErrGiteeCommitConflict
	}
	return candidate, nil
}

func (git giteeGit) head(ctx context.Context, target, defaultBranch string) (string, error) {
	raw, err := git.run(ctx, "", "ls-remote", "--symref", "--", git.remote, "HEAD", target)
	if err != nil {
		return "", err
	}
	var gitDefault, defaultHead, head string
	for line := range strings.SplitSeq(raw, "\n") {
		left, right, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if right == "HEAD" && strings.HasPrefix(left, "ref: ") {
			gitDefault = strings.TrimPrefix(left, "ref: ")
		} else if right == "HEAD" {
			defaultHead = left
		}
		if right == target {
			if head != "" || !giteeSHA1.MatchString(left) {
				return "", ErrGiteeCommitUnknown
			}
			head = left
		}
	}
	if gitDefault != "refs/heads/"+defaultBranch || gitDefault == target || !giteeSHA1.MatchString(defaultHead) {
		return "", fmt.Errorf("%w：Git 与仓库元信息的默认分支无法核对", ErrGiteeCommitPermission)
	}
	return head, nil
}
