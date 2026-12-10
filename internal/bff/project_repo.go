package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 项目绑定 Git 仓库（#229）：绑定时只存仓库标识与凭据引用，凭据密文在状态存储里。
// 绑定后可验证仓库可访问，并把一组代码文件提交到指定分支。

// scmHTTPClient 可在测试里替换，用来打 httptest 假仓库服务；生产为 nil（默认客户端）。
var scmHTTPClient *http.Client

type repoInput struct {
	Provider     string `json:"provider"`
	Repo         string `json:"repo"`
	Branch       string `json:"branch"`
	Subdir       string `json:"subdir"`
	AutoPR       bool   `json:"autoPr"`
	CredentialID string `json:"credentialId"`
}

func repoBindingKey(b *store.RepoBinding) string {
	if b == nil {
		return ""
	}
	return strings.Join([]string{b.Provider, b.Repo, b.Branch, b.Subdir, b.CredentialID}, "\x00")
}

// normalizeBranch 只做去空白：空着就是「还没定」。
//
// 为什么不默认 main：仓库的默认分支可能是 master / develop，i3 替它写 main
// 会让现状读取读错分支，也让首次提交落到一个不存在的分支上。空值时由读取方
// 问仓库要默认分支（见 repo_baseline.go 的 readBaseline 与 wf 的提交步骤）。
func normalizeBranch(branch string) string {
	return strings.TrimSpace(branch)
}

// normalizeRepoBinding 校验输入，并确认引用的凭据存在、未吊销且提供方一致。
func (s *Server) normalizeRepoBinding(ctx context.Context, in repoInput) (store.RepoBinding, error) {
	provider, err := gitcred.NormalizeProvider(in.Provider)
	if err != nil {
		return store.RepoBinding{}, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	repo := strings.Trim(strings.TrimSpace(in.Repo), "/")
	if provider == gitcred.GiteeProvider {
		if in.AutoPR {
			return store.RepoBinding{}, fmt.Errorf("%w：%w", errBadRequest, gitcred.ErrGiteeReadOnly)
		}
		repo, err = scm.NormalizeGiteeRepository(in.Repo)
		if err != nil {
			return store.RepoBinding{}, fmt.Errorf("%w：%w", errBadRequest, err)
		}
	}
	if repo == "" {
		return store.RepoBinding{}, fmt.Errorf("%w：请填写仓库地址（如 owner/repo 或 GitLab 项目路径）", errBadRequest)
	}
	if len([]rune(repo)) > 200 {
		return store.RepoBinding{}, fmt.Errorf("%w：仓库地址过长", errBadRequest)
	}
	credID := strings.TrimSpace(in.CredentialID)
	if credID == "" {
		return store.RepoBinding{}, fmt.Errorf("%w：请选择 Git 访问凭据", errBadRequest)
	}
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return store.RepoBinding{}, err
	}
	meta, ok := replayGitCredentials(facts)[credID]
	if !ok {
		return store.RepoBinding{}, fmt.Errorf("%w：凭据 %s 不存在", errBadRequest, credID)
	}
	if meta.Revoked {
		return store.RepoBinding{}, fmt.Errorf("%w：凭据 %s 已吊销", errBadRequest, credID)
	}
	if meta.Provider != provider {
		return store.RepoBinding{}, fmt.Errorf("%w：凭据提供方是 %s，与所选 %s 不一致", errBadRequest, meta.Provider, provider)
	}
	return store.RepoBinding{
		Provider: provider, Repo: repo, Branch: normalizeBranch(in.Branch),
		Subdir: strings.Trim(strings.TrimSpace(in.Subdir), "/"), AutoPR: in.AutoPR, CredentialID: credID,
	}, nil
}

// credentialFor 解密凭据，返回 token 与实例地址。
func (s *Server) credentialFor(ctx context.Context, id string) (gitcred.Meta, string, string, error) {
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return gitcred.Meta{}, "", "", err
	}
	meta, ok := replayGitCredentials(facts)[id]
	if !ok {
		return gitcred.Meta{}, "", "", fmt.Errorf("%w：凭据 %s 不存在", errNotFound, id)
	}
	if meta.Revoked {
		return meta.Meta, "", "", fmt.Errorf("%w：凭据 %s 已吊销", errBadRequest, id)
	}
	cs, err := s.gitCredentialStore()
	if err != nil {
		return meta.Meta, "", "", err
	}
	sec, err := cs.LoadRevision(ctx, id, meta.Revision)
	if err != nil {
		return meta.Meta, "", "", err
	}
	if err := s.verifyGitCredentialRead(ctx, meta, sec.Provider, sec.Revision); err != nil {
		return meta.Meta, "", "", err
	}
	return meta.Meta, sec.BaseURL, sec.Token, nil
}

func (s *Server) projectRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	for _, p := range pv.Projects {
		if p.ID == id {
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "repo": p.Repo})
			return nil
		}
	}
	return fmt.Errorf("%w：项目 %s 不存在", errNotFound, id)
}

func (s *Server) bindProjectRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in repoInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	binding, err := s.normalizeRepoBinding(r.Context(), in)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	found := false
	for _, p := range pv.Projects {
		if p.ID == id {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, id)
	}
	source, err := s.loadRepoBaselineSource(r.Context(), binding)
	if err != nil {
		return err
	}
	if _, err := s.Log.Append(r.Context(), projectsLog, store.FactProjectRepoBound, c.Role.String(),
		map[string]any{"id": id, "repo": binding}); err != nil {
		return err
	}
	s.publish("projects", store.FactProjectRepoBound, map[string]any{"id": id})
	resp := map[string]any{"id": id, "repo": binding}
	// 绑定即读一遍现状：先建项目后绑仓库也要有「现在是什么样」，
	// 否则用户得自己知道去点「重新读取」。已验证 head 后的现状读取失败，只带回原因。
	if base, err := s.readBaseline(r.Context(), id, source, c.Role.String()); err != nil {
		resp["repoBaselineError"] = err.Error()
	} else {
		if _, err := s.Log.Append(r.Context(), projectsLog, store.FactRepoBaseline, c.Role.String(), base); err != nil {
			resp["repoBaselineError"] = err.Error()
		} else {
			s.publish(projectsLog, store.FactRepoBaseline, map[string]any{"id": id})
			resp["repoBaseline"] = base
		}
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) unbindProjectRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	if _, err := s.Log.Append(r.Context(), projectsLog, store.FactProjectRepoUnbound, c.Role.String(),
		map[string]any{"id": id}); err != nil {
		return err
	}
	s.publish("projects", store.FactProjectRepoUnbound, map[string]any{"id": id})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "repo": nil})
	return nil
}

func (s *Server) testProjectRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var binding *store.RepoBinding
	for _, p := range pv.Projects {
		if p.ID == r.PathValue("id") {
			binding = p.Repo
		}
	}
	if binding == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "项目还没有绑定仓库"})
		return nil
	}
	if binding.Provider == gitcred.GiteeProvider {
		if _, err := s.loadRepoBaselineSource(r.Context(), *binding); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return nil
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return nil
	}
	_, baseURL, token, err := s.credentialFor(r.Context(), binding.CredentialID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return nil
	}
	if err := scm.TestRepo(r.Context(), scmHTTPClient, scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) commitProjectRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in struct {
		Branch  string            `json:"branch"`
		Message string            `json:"message"`
		Files   map[string]string `json:"files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if len(in.Files) == 0 {
		return fmt.Errorf("%w：没有要提交的文件", errBadRequest)
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var binding *store.RepoBinding
	for _, p := range pv.Projects {
		if p.ID == r.PathValue("id") {
			binding = p.Repo
		}
	}
	if binding == nil {
		return fmt.Errorf("%w：项目还没有绑定仓库", errBadRequest)
	}
	if binding.Provider == gitcred.GiteeProvider {
		return s.commitGiteeProjectRepo(w, r, c, *binding, in.Branch, in.Message, in.Files)
	}
	_, baseURL, token, err := s.credentialFor(r.Context(), binding.CredentialID)
	if err != nil {
		return err
	}
	files := make(map[string]string, len(in.Files))
	for path, content := range in.Files {
		files[joinSubdir(binding.Subdir, path)] = content
	}
	branch := normalizeBranch(in.Branch)
	if branch == "" {
		branch = binding.Branch
	}
	ref := scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}
	if branch == "" {
		// 绑定与请求都没有分支：问仓库要默认分支，而不是替它写 main。
		b, err := scm.DefaultBranch(r.Context(), scmHTTPClient, ref)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return nil
		}
		branch = b
		if branch == "" {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "仓库还没有默认分支（空仓库），无法提交"})
			return nil
		}
	}
	sha, err := scm.Commit(r.Context(), scmHTTPClient, scm.CommitRequest{
		Ref:     ref,
		Branch:  branch,
		Message: in.Message,
		Files:   files,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"commit": sha, "branch": branch})
	return nil
}

func joinSubdir(subdir, path string) string {
	subdir = strings.Trim(subdir, "/")
	path = strings.TrimLeft(path, "/")
	if subdir == "" {
		return path
	}
	return subdir + "/" + path
}
