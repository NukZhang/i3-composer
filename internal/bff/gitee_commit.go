package bff

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

type giteeWriteTarget struct {
	Project      string `json:"project"`
	Repo         string `json:"repo"`
	RepoID       int64  `json:"repoId"`
	Branch       string `json:"branch"`
	CredentialID string `json:"credentialId"`
	ReviewBase   string `json:"reviewBase"`
	commit       func(context.Context, *http.Client, scm.CommitRequest) (string, error)
}

// ConfigureGiteeWrite 由部署端授权一个精确目标。仅靠可编辑的项目绑定无法开启写入。
func (s *Server) ConfigureGiteeWrite(raw string) error {
	if raw == "" {
		return nil
	}
	var target giteeWriteTarget
	if json.Unmarshal([]byte(raw), &target) != nil || target.Project == "" || target.CredentialID == "" ||
		target.RepoID <= 0 || !scm.GiteeTaskBranch(target.Branch) {
		return errors.New("I3_GITEE_WRITE_TARGET 需要项目、仓库 ID、凭据引用和明确的 i3 任务分支")
	}
	if target.ReviewBase != "" && (!scm.GiteeReviewBase(target.ReviewBase) || target.ReviewBase == target.Branch) {
		return errors.New("I3_GITEE_WRITE_TARGET 的 reviewBase 必须是区别于任务分支的有效目标分支")
	}
	repo, err := scm.NormalizeGiteeRepository(target.Repo)
	if err != nil {
		return err
	}
	target.Repo, target.commit = repo, scm.Commit
	s.giteeWrite = &target
	return nil
}

// giteePushAttempt 是外部副作用的执行标记。远端拒绝时项目账本不留下业务事实。
type giteePushAttempt struct {
	Digest     string `json:"digest"`
	BaseBranch string `json:"baseBranch"`
	BaseSHA    string `json:"baseSha"`
	Candidate  string `json:"candidate"`
}

func (s *Server) commitGiteeProjectRepo(w http.ResponseWriter, r *http.Request, c reqCtx, binding store.RepoBinding, branch, message string, files map[string]string) error {
	target := s.giteeWrite
	if target == nil {
		return fmt.Errorf("%w：%w", errBadRequest, gitcred.ErrGiteeReadOnly)
	}
	id := r.PathValue("id")
	if id != target.Project || !strings.EqualFold(binding.Repo, target.Repo) ||
		binding.CredentialID != target.CredentialID || branch != target.Branch || binding.AutoPR {
		return ErrForbidden
	}
	if strings.TrimSpace(message) == "" || strings.ContainsRune(message, 0) {
		return fmt.Errorf("%w：请填写有效的提交说明", errBadRequest)
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		return fmt.Errorf("%w：Gitee 提交需要不超过 128 字节的 Idempotency-Key，重试时请复用", errBadRequest)
	}
	prefixed := make(map[string]string, len(files))
	for path, content := range files {
		fullPath := joinSubdir(binding.Subdir, path)
		if !scm.GiteeCommitPath(path) || !scm.GiteeCommitPath(fullPath) {
			return fmt.Errorf("%w：Gitee 提交包含无效的文件路径", errBadRequest)
		}
		prefixed[fullPath] = content
	}
	ctx := r.Context()
	meta, baseURL, token, err := s.credentialFor(ctx, binding.CredentialID)
	if err != nil {
		return err
	}
	if meta.Provider != gitcred.GiteeProvider {
		return ErrForbidden
	}
	facts, row, bindingSeq, err := s.giteeCommitProjectState(ctx, id, binding)
	if err != nil {
		return err
	}
	scope, _ := json.Marshal([]any{id, target.RepoID, branch, key})
	operationID := fmt.Sprintf("%x", sha256.Sum256(scope))
	op := "gitee/repo/commit/" + operationID
	command, err := json.Marshal([]any{repoBindingKey(&binding), message, prefixed})
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(command))
	recorded, err := giteeCommitReceipt(facts, op, digest)
	if err != nil {
		return err
	}
	stateKey := s.Log.Prefix() + op
	storeClient := s.Log.Client()
	raw, _, err := storeClient.GetState(ctx, s.Log.StateStore(), stateKey)
	if err != nil {
		return err
	}
	attempt := giteePushAttempt{Digest: digest}
	var date string
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &attempt); err != nil || attempt.Candidate == "" {
			return errors.New("Gitee 提交的执行标记无法核对")
		}
		if digest != attempt.Digest {
			return fmt.Errorf("%w：同一 Gitee 提交幂等键对应不同请求", store.ErrSnapshotChanged)
		}
	} else if recorded.Candidate != "" {
		attempt = recorded
	} else {
		base := row.Baseline
		if base == nil || base.Seq < bindingSeq || base.State != "read" || base.Provider != binding.Provider ||
			!strings.EqualFold(base.Repo, binding.Repo) || base.Branch == "" || base.Commit == "" || base.Head != base.Commit ||
			(binding.Branch != "" && base.Branch != binding.Branch) {
			return fmt.Errorf("%w：请先为当前仓库绑定读取并记录基线提交", errBadRequest)
		}
		attempt.BaseBranch, attempt.BaseSHA = base.Branch, base.Commit
		date = facts[base.Seq-1].At
	}
	checkAuthority := func(ctx context.Context) error {
		_, _, currentSeq, err := s.giteeCommitProjectState(ctx, id, binding)
		if err != nil {
			return err
		}
		current, _, currentToken, err := s.credentialFor(ctx, binding.CredentialID)
		if err != nil {
			return err
		}
		if currentSeq != bindingSeq || current.Provider != binding.Provider || currentToken != token {
			return fmt.Errorf("%w：仓库绑定或凭据已经变化，请重新核对", store.ErrSnapshotChanged)
		}
		return nil
	}
	req := scm.CommitRequest{
		Ref:    scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: target.Repo, Token: token},
		Branch: branch, Message: message, Files: prefixed, ForkFrom: attempt.BaseBranch,
		GiteeRepoID: target.RepoID, BaseSHA: attempt.BaseSHA, CommitDate: date,
		OperationID: operationID, VerifiedSHA: recorded.Candidate, AttemptSHA: attempt.Candidate,
		ClaimPush: func(ctx context.Context, candidate string) error {
			if err := checkAuthority(ctx); err != nil {
				return err
			}
			claimed := attempt
			claimed.Candidate = candidate
			// ETag 0 要求尚无执行标记。只有赢得写入权的一次请求可以发送 push。
			err := storeClient.CreateState(ctx, s.Log.StateStore(), stateKey, claimed)
			if errors.Is(err, dapr.ErrConflict) {
				return scm.ErrGiteeCommitUnknown
			}
			if err != nil {
				return err
			}
			return nil
		},
	}
	sha, err := target.commit(ctx, scmHTTPClient, req)
	if err != nil {
		writeJSON(w, giteeCommitHTTPStatus(err), map[string]string{"error": err.Error()})
		return nil
	}
	receiptCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	if err := checkAuthority(receiptCtx); err != nil {
		return err
	}
	facts, _, _, err = s.giteeCommitProjectState(receiptCtx, id, binding)
	if err != nil {
		return err
	}
	recorded, err = giteeCommitReceipt(facts, op, digest)
	if err != nil {
		return err
	}
	if recorded.Candidate == "" {
		if _, err := s.Log.AppendOp(receiptCtx, projectsLog, op, store.FactRepoCommitted, c.Role.String(), map[string]any{
			"id": id, "provider": binding.Provider, "repo": target.Repo, "repoId": target.RepoID, "requestDigest": digest,
			"branch": branch, "base": attempt.BaseBranch, "baseSha": attempt.BaseSHA, "repoCommit": sha,
		}, store.AppendCondition{AfterSeq: facts[len(facts)-1].Seq}); err != nil {
			return err
		}
		s.publish(projectsLog, store.FactRepoCommitted, map[string]any{"id": id})
	} else if recorded.Candidate != sha {
		return scm.ErrGiteeCommitConflict
	}
	writeJSON(w, http.StatusOK, map[string]string{"commit": sha, "branch": branch})
	return nil
}

func giteeCommitReceipt(facts []store.Fact, op, digest string) (giteePushAttempt, error) {
	for _, fact := range facts {
		if fact.Type != store.FactRepoCommitted || fact.OpID != op {
			continue
		}
		var receipt struct {
			SHA        string `json:"repoCommit"`
			Digest     string `json:"requestDigest"`
			BaseBranch string `json:"base"`
			BaseSHA    string `json:"baseSha"`
		}
		if err := json.Unmarshal(fact.Payload, &receipt); err != nil || receipt.SHA == "" {
			return giteePushAttempt{}, errors.New("已记录的 Gitee 提交回执缺少 SHA")
		}
		if receipt.Digest != digest {
			return giteePushAttempt{}, fmt.Errorf("%w：同一 Gitee 提交幂等键对应不同请求", store.ErrSnapshotChanged)
		}
		return giteePushAttempt{digest, receipt.BaseBranch, receipt.BaseSHA, receipt.SHA}, nil
	}
	return giteePushAttempt{}, nil
}

func (s *Server) giteeCommitProjectState(ctx context.Context, id string, binding store.RepoBinding) ([]store.Fact, *store.ProjectRow, int, error) {
	facts, err := s.Log.Load(ctx, projectsLog)
	if err != nil {
		return nil, nil, 0, err
	}
	view, err := store.ProjectProjects(facts)
	if err != nil {
		return nil, nil, 0, err
	}
	var bindingSeq int
	for _, fact := range facts {
		if fact.Type == store.FactProjectRepoBound || fact.Type == store.FactProjectRepoUnbound || fact.Type == store.FactProjectCreated {
			var change struct{ ID string }
			if json.Unmarshal(fact.Payload, &change) == nil && change.ID == id {
				bindingSeq = fact.Seq
			}
		}
	}
	for _, row := range view.Projects {
		if row.ID == id && row.Repo != nil && !row.Archived && *row.Repo == binding {
			return facts, &row, bindingSeq, nil
		}
	}
	return nil, nil, 0, fmt.Errorf("%w：项目仓库绑定已变化或项目已归档", store.ErrSnapshotChanged)
}

func giteeCommitHTTPStatus(err error) int {
	switch {
	case errors.Is(err, scm.ErrGiteeCommitPermission), errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, scm.ErrGiteeCommitConflict), errors.Is(err, store.ErrSnapshotChanged):
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}
