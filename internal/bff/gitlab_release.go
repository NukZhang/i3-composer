package bff

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitlab"
	"github.com/zhangkun/i3-composer/internal/store"
)

type gitLabReleaseClient interface {
	Export(context.Context, string, map[string]string) (string, error)
	Start(context.Context, string, map[string]string) (gitlab.Pipeline, error)
	Get(context.Context, int64) (gitlab.Pipeline, error)
	Result(context.Context, int64) (gitlab.Result, error)
	ConfirmedFailure(context.Context, int64, string, string) (bool, error)
}

// 首期固定一份 PBC 和一份运行环境，页面输入不能指定 GitLab 仓库或部署主机。
type gitLabSITTarget struct {
	unit, publicURL string
	origin          *url.URL
	projectID       int64
	client          gitLabReleaseClient
}

func (s *Server) ConfigureGitLabSIT() error {
	unit := os.Getenv("I3_GITLAB_SIT_UNIT")
	if unit == "" {
		return nil
	}
	projectID, err := strconv.ParseInt(os.Getenv("I3_GITLAB_SIT_PROJECT"), 10, 64)
	if err != nil || projectID <= 0 {
		return errors.New("I3_GITLAB_SIT_PROJECT 必须是 GitLab 数字项目 ID")
	}
	origin, err := url.Parse(os.Getenv("I3_GITLAB_SIT_ORIGIN"))
	if err != nil || !releaseOriginOK(origin) {
		return errors.New("I3_GITLAB_SIT_ORIGIN 必须是 GitLab HTTP(S) 入口")
	}
	publicURL, err := url.Parse(os.Getenv("I3_GITLAB_SIT_URL"))
	if err != nil || !releaseOriginOK(publicURL) || net.ParseIP(publicURL.Hostname()) == nil || publicURL.Port() == "" {
		return errors.New("I3_GITLAB_SIT_URL 必须是 HTTP(S) 的 IP 和端口")
	}
	secret, err := os.ReadFile(os.Getenv("I3_GITLAB_SIT_TOKEN_FILE"))
	if err != nil || strings.TrimSpace(string(secret)) == "" {
		return errors.New("I3_GITLAB_SIT_TOKEN_FILE 未提供可用凭据")
	}
	client, err := gitlab.New(origin.String(), projectID, strings.TrimSpace(string(secret)), nil)
	if err != nil {
		return err
	}
	s.gitLabSIT = &gitLabSITTarget{unit: unit, projectID: projectID, origin: origin,
		publicURL: strings.TrimRight(publicURL.String(), "/"), client: client}
	return nil
}

func releaseOriginOK(address *url.URL) bool {
	return address != nil && (address.Scheme == "http" || address.Scheme == "https") &&
		address.Hostname() != "" && address.User == nil && (address.Path == "" || address.Path == "/") &&
		address.RawQuery == "" && address.Fragment == ""
}

func (t *gitLabSITTarget) matches(batch store.ReleaseBatch) bool {
	return t != nil && batch.Remote != nil && (batch.Remote.Provider == "" || batch.Remote.Provider == "gitlab") && len(batch.Units) == 1 &&
		batch.Units[0].ID == t.unit && batch.Remote.ProjectID == t.projectID && batch.Remote.PublicURL == t.publicURL
}

func (t *gitLabSITTarget) includes(env string, units []store.ReleaseUnit) bool {
	if t == nil || env != "SIT" {
		return false
	}
	for _, unit := range units {
		if unit.ID == t.unit {
			return true
		}
	}
	return false
}

func (s *Server) recordGitLabRelease(r *http.Request, c reqCtx, batch *store.ReleaseBatch, rollbackID string) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	t := s.gitLabSIT
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	view, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	id := s.nextBatchID(r.Context(), batch.Proj)
	batch.ID, batch.Status = id, "pending"
	identity := sha256.Sum256([]byte(s.Log.Prefix() + "/" + batch.Proj + "/" + id + "/" + t.unit))
	batch.Remote = &store.RemoteRelease{ProjectID: t.projectID, PublicURL: t.publicURL,
		Ref: fmt.Sprintf("i3-sit-%x", identity[:16]), RollbackOf: rollbackID}
	var active, previous *store.ReleaseBatch
	for i := range view.Batches {
		other := &view.Batches[i]
		if !t.matches(*other) {
			continue
		}
		switch {
		case other.Status == "pending":
			return fmt.Errorf("%w：%s 正在发布，完成后再试", errBadRequest, other.ID)
		case other.Proj != batch.Proj:
			continue
		case other.Status == "active" && active == nil:
			active = other
		case other.Status == "superseded" && other.Remote.ImageDigest != "" && previous == nil:
			previous = other
		}
	}
	if rollbackID != "" {
		if active == nil || active.ID != rollbackID || previous == nil {
			return fmt.Errorf("%w：当前远端批次没有可恢复的上一个成功版本", errBadRequest)
		}
		batch.Units = []store.ReleaseUnit{previous.Units[0]}
		batch.Units[0].URL, batch.Units[0].Status = "", ""
		batch.Remote.RollbackImage, batch.Remote.RollbackSource = previous.Remote.ImageDigest, previous.Remote.CommitSHA
		if previous.Remote.RollbackSource != "" {
			batch.Remote.RollbackSource = previous.Remote.RollbackSource
		}
	}
	_, err = s.sharedLog().Append(r.Context(), releasesLog, store.FactReleaseBatch, batch.By, *batch,
		store.AppendCondition{AfterSeq: view.Seq})
	if errors.Is(err, store.ErrSnapshotChanged) {
		return fmt.Errorf("%w：发布记录已变化，请刷新后重试", errBadRequest)
	}
	return err
}

// 从账本中的待发布批次恢复。在工作台重启或请求断开后，继续追同一个 GitLab ref 和流水线。
func (s *Server) RunGitLabSIT(ctx context.Context) {
	if s.gitLabSIT == nil {
		return
	}
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.syncGitLabSIT(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("同步 GitLab SIT 发布", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) syncGitLabSIT(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	view, err := s.loadReleases(ctx)
	if err != nil {
		return err
	}
	for i := len(view.Batches) - 1; i >= 0; i-- {
		batch := view.Batches[i]
		if batch.Status == "pending" && s.gitLabSIT.matches(batch) {
			return s.advanceGitLabRelease(ctx, batch)
		}
	}
	return nil
}

func (s *Server) advanceGitLabRelease(ctx context.Context, batch store.ReleaseBatch) error {
	t, remote, unit := s.gitLabSIT, batch.Remote, batch.Units[0]
	record := func(update store.RemoteReleaseUpdate) error {
		update.ID, update.Proj = batch.ID, batch.Proj
		_, err := s.sharedLog().AppendOp(ctx, releasesLog, "gitlab/"+remote.Ref+"/"+update.Phase,
			store.FactReleaseRemote, "i3-gitlab", update)
		return err
	}
	fail := func(reason string) error {
		return record(store.RemoteReleaseUpdate{Phase: "failed", Reason: reason})
	}
	gitLabFailure := func(err error) error {
		if gitlab.IsPermanent(err) {
			return fail(err.Error())
		}
		return err
	}
	verify := func(err error) error {
		if !remote.VerificationPending {
			return record(store.RemoteReleaseUpdate{Phase: "verify"})
		}
		return err
	}
	if remote.CommitSHA == "" {
		files, err := s.lockedGoSource(ctx, unit)
		if err != nil {
			return fail("无法读取已锁定发布源码")
		}
		sha, err := t.client.Export(ctx, remote.Ref, files)
		if err != nil {
			return gitLabFailure(err)
		}
		return record(store.RemoteReleaseUpdate{Phase: "exported", CommitSHA: sha})
	}
	if remote.PipelineID == 0 {
		variables := map[string]string{"I3_PUBLIC_URL": remote.PublicURL, "I3_COMMIT": unit.Commit, "I3_RELEASE_SHA": remote.CommitSHA}
		if remote.RollbackImage != "" {
			variables["I3_ROLLBACK_IMAGE"], variables["I3_ROLLBACK_SOURCE_SHA"] = remote.RollbackImage, remote.RollbackSource
		}
		run, err := t.client.Start(ctx, remote.Ref, variables)
		if err != nil {
			return gitLabFailure(err)
		}
		if run.SHA != remote.CommitSHA {
			return fail("GitLab 流水线与锁定的源码提交不一致")
		}
		link := ""
		if pipelineURL, err := url.Parse(run.WebURL); err == nil && strings.HasPrefix(pipelineURL.Path, "/") {
			link = t.origin.ResolveReference(&url.URL{Path: pipelineURL.Path}).String()
		}
		return record(store.RemoteReleaseUpdate{Phase: "running", PipelineID: run.ID, PipelineURL: link})
	}
	run, err := t.client.Get(ctx, remote.PipelineID)
	if err != nil {
		return gitLabFailure(err)
	}
	if run.SHA != remote.CommitSHA {
		return fail("GitLab 流水线的提交发生变化")
	}
	switch run.Status {
	case "failed", "canceled", "skipped":
		rejected, err := t.client.ConfirmedFailure(ctx, run.ID, remote.CommitSHA, remote.PublicURL)
		if err != nil || !rejected {
			return verify(fmt.Errorf("GitLab 流水线 #%d 已结束，等待确认 SIT 实际运行状态", run.ID))
		}
		return fail("GitLab 流水线未完成部署，请查看流水线日志")
	case "success":
		result, err := t.client.Result(ctx, run.ID)
		if err != nil {
			return verify(err)
		}
		if result.CommitSHA != remote.CommitSHA || !remoteImageID.MatchString(result.ImageDigest) || result.URL != remote.PublicURL ||
			(remote.RollbackImage != "" && result.ImageDigest != remote.RollbackImage) {
			return verify(errors.New("GitLab 部署结果与批次锁定的版本或地址不一致"))
		}
		if !remoteSITHealthy(ctx, remote.PublicURL, unit.ID, unit.Commit) {
			return verify(errors.New("GitLab 流水线已完成，等待公网地址返回本批提交的健康检查"))
		}
		d := store.Deploy{ID: "release", Tag: unit.Tag, Commit: unit.Commit, URL: result.URL, Env: batch.Env,
			At: stampNow(), By: batch.By, Status: "success", Batch: batch.ID}
		if _, err := s.Log.AppendOp(ctx, unit.ID, "gitlab/"+remote.Ref+"/deployed", store.FactDeploySucceeded, "i3-gitlab", d); err != nil {
			return err
		}
		if remote.RollbackOf != "" {
			payload := map[string]any{"url": remote.PublicURL, "batch": remote.RollbackOf, "reason": "GitLab SIT 回滚", "at": stampNow()}
			if _, err := s.Log.AppendOp(ctx, unit.ID, "gitlab/"+remote.Ref+"/rollback", store.FactDeployRolledback, "i3-gitlab", payload); err != nil {
				return err
			}
		}
		return record(store.RemoteReleaseUpdate{Phase: "deployed", ImageDigest: result.ImageDigest})
	}
	return nil
}

func (s *Server) lockedGoSource(ctx context.Context, release store.ReleaseUnit) (map[string]string, error) {
	facts, err := s.Log.Load(ctx, release.ID)
	if err != nil {
		return nil, err
	}
	view, err := store.Project(release.ID, facts)
	if err != nil {
		return nil, err
	}
	for _, commit := range view.Commits {
		if commit.No != release.Commit || commit.Digest != release.Digest || commit.Tag != release.Tag || commit.Execution != nil {
			continue
		}
		version, ok := domain.Find(view.Versions, domain.Code, commit.Tree[domain.Code])
		if ok && version.Files["go.mod"] != "" {
			return version.Files, nil
		}
	}
	return nil, errors.New("未找到匹配的 Go 发布源码")
}

var remoteImageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func remoteSITHealthy(ctx context.Context, origin, unit, commit string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/healthz", nil)
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var health struct {
		OK     bool   `json:"ok"`
		Unit   string `json:"unit"`
		Commit string `json:"commit"`
	}
	return response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&health) == nil &&
		health.OK && health.Unit == unit && health.Commit == commit
}
