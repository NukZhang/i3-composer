package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// ConfigureDefaultGitLab 从环境变量读取未绑定外部仓库时的默认托管 GitLab 群组配置。
func (s *Server) ConfigureDefaultGitLab() error {
	cfg, err := scm.LoadDefaultGitLabFromEnv()
	if err != nil {
		return err
	}
	s.defaultGitLab = cfg
	return nil
}

// SetDefaultGitLab 显式注入默认托管 GitLab 配置（供测试和装配使用）。
func (s *Server) SetDefaultGitLab(cfg *scm.DefaultGitLab) {
	s.defaultGitLab = cfg
}

// DefaultGitLab 返回当前实例的默认托管 GitLab 配置（只读）。
func (s *Server) DefaultGitLab() *scm.DefaultGitLab {
	return s.defaultGitLab
}

// ReadPrototypeBytes 从原件制品库读取上传的原型原件字节。
func (s *Server) ReadPrototypeBytes(meta store.PrototypeImport) ([]byte, error) {
	if s == nil || s.Pipe == nil || s.Pipe.Store == nil || strings.TrimSpace(meta.Digest) == "" {
		return nil, errors.New("原件制品库不可用")
	}
	return s.Pipe.Store.Get(meta.Digest)
}

type unitRepoSyncResult struct {
	OK         bool                   `json:"ok"`
	Created    bool                   `json:"created,omitempty"`
	Managed    bool                   `json:"managed,omitempty"`
	Repo       *store.UnitRepoBinding `json:"repo,omitempty"`
	Branch     string                 `json:"branch,omitempty"`
	Commit     string                 `json:"commit,omitempty"`
	RepoCommit string                 `json:"repoCommit,omitempty"`
	WebURL     string                 `json:"webUrl,omitempty"`
	FilesCount int                    `json:"filesCount,omitempty"`
	Message    string                 `json:"message,omitempty"`
}

// unitRepo 返回单个交付单元的仓库托管状态、默认 GitLab 群组摘要及最近同步回执。
func (s *Server) unitRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	id := strings.TrimSpace(r.PathValue("id"))
	unit, err := s.registeredUnit(r.Context(), id)
	if err != nil {
		return err
	}
	projectRepo, err := s.projectRepoForProject(r.Context(), unit.Proj)
	if err != nil {
		return err
	}
	var lastSync *store.RepoSyncRecord
	if facts, err := s.Log.Load(r.Context(), id); err == nil {
		if v, err := store.Project(id, facts); err == nil {
			if v.LastRepoSync != nil {
				cp := *v.LastRepoSync
				if cp.Managed && s.defaultGitLab != nil && cp.Repo != "" {
					cp.WebURL = strings.TrimRight(s.defaultGitLab.BaseURL, "/") + "/" + strings.TrimLeft(cp.Repo, "/")
				}
				lastSync = &cp
			}
		}
	}
	var unitRepoBinding *store.UnitRepoBinding
	if unit.Repo != nil {
		cp := *unit.Repo
		if cp.Managed && s.defaultGitLab != nil && cp.Repo != "" {
			cp.BaseURL = s.defaultGitLab.BaseURL
			cp.WebURL = strings.TrimRight(s.defaultGitLab.BaseURL, "/") + "/" + strings.TrimLeft(cp.Repo, "/")
		}
		unitRepoBinding = &cp
	}
	resp := map[string]any{
		"unit":          id,
		"repo":          unitRepoBinding,
		"projectRepo":   projectRepo,
		"defaultGitLab": s.defaultGitLab.PublicSummary(),
		"lastSync":      lastSync,
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

type unitRepoFileMeta struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
	Label  string `json:"label,omitempty"`
}

func classifyUnitRepoFile(p string) unitRepoFileMeta {
	switch p {
	case domain.SpecFeaturePath, domain.SpecManifestPath:
		return unitRepoFileMeta{Kind: "spec", Label: "Spec Kit 同步配置"}
	case "README.md":
		return unitRepoFileMeta{Kind: "readme", Label: "工程索引"}
	case "docs/brd.md":
		return unitRepoFileMeta{Kind: "doc", Target: "brd", Label: "项目 BRD"}
	case "docs/prd.md":
		return unitRepoFileMeta{Kind: "doc", Target: "plan/prd", Label: "需求规格 PRD"}
	case "docs/ad.md":
		return unitRepoFileMeta{Kind: "doc", Target: "plan/ad", Label: "架构设计 AD"}
	case "docs/ad-contract.json":
		return unitRepoFileMeta{Kind: "doc", Target: "plan/ad", Label: "AD 结构化契约"}
	case "docs/project-ad.md":
		return unitRepoFileMeta{Kind: "doc", Target: "ad-overview", Label: "项目宏观 AD"}
	case "docs/at.md":
		return unitRepoFileMeta{Kind: "doc", Target: "plan/at", Label: "验收测试 AT"}
	case "docs/backlog.md":
		return unitRepoFileMeta{Kind: "doc", Target: "build/backlog", Label: "需求池 Backlog"}
	default:
		if strings.HasPrefix(p, "prototype/") {
			return unitRepoFileMeta{Kind: "prototype", Target: "proto", Label: "交互原型"}
		}
		if strings.HasPrefix(p, "specs/") {
			parts := strings.Split(strings.TrimPrefix(p, "specs/"), "/")
			if len(parts) >= 2 && parts[0] != "" {
				itemID := parts[0]
				return unitRepoFileMeta{
					Kind:   "spec",
					Target: "item/" + itemID,
					Label:  "Spec · " + itemID,
				}
			}
			return unitRepoFileMeta{Kind: "spec", Label: "Spec 过程文档"}
		}
		return unitRepoFileMeta{Kind: "doc", Label: "工程文档"}
	}
}

func normalizeRepoFilePath(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	clean := path.Clean(p)
	if clean == "." || clean == "/" || strings.HasPrefix(clean, "../") || clean == ".." {
		return ""
	}
	return clean
}

type unitRepoBundle struct {
	unit        store.Unit
	projectName string
	projectRepo *store.RepoBinding
	view        *store.View
	allFiles    map[string]string
	codePaths   map[string]struct{}
}

// loadUnitRepoBundle 按与 GitLab 同步完全一致的口径汇总交付单元的工程文档、原型与源码文件。
func (s *Server) loadUnitRepoBundle(ctx context.Context, unitID string) (unitRepoBundle, error) {
	unit, err := s.registeredUnit(ctx, unitID)
	if err != nil {
		return unitRepoBundle{}, err
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return unitRepoBundle{}, err
	}
	var (
		projectName string
		projectRepo *store.RepoBinding
	)
	for _, p := range pv.Projects {
		if p.ID == unit.Proj {
			projectName = p.Name
			projectRepo = p.Repo
			break
		}
	}
	unitFacts, err := s.sharedLog().Load(ctx, unitsLog)
	if err != nil {
		return unitRepoBundle{}, err
	}
	var brd *store.BRDView
	var projectMacroAD *store.ADDesignRunView
	if unit.Proj != "" {
		brd, _ = store.ProjectBRD(unitFacts, unit.Proj)
		if designFacts, derr := s.sharedLog().Load(ctx, store.ADDesignLedger); derr == nil {
			if runs, rerr := store.ProjectADDesignRuns(designFacts, unit.Proj); rerr == nil {
				if doneRun := adFindDoneSnapshotRun(runs, ""); doneRun != nil {
					cp := *doneRun
					projectMacroAD = &cp
				}
			}
		}
	}
	pbcFacts, err := s.Log.Load(ctx, unitID)
	if err != nil {
		return unitRepoBundle{}, err
	}
	v, err := store.Project(unitID, pbcFacts)
	if err != nil {
		return unitRepoBundle{}, err
	}

	allFiles := store.BuildUnitRepoFiles(store.UnitRepoBundleInput{
		ProjectName:    projectName,
		Unit:           unit,
		BRD:            brd,
		View:           v,
		ProjectMacroAD: projectMacroAD,
		ReadPrototype:  s.ReadPrototypeBytes,
	})

	// 与 store.BuildUnitRepoFiles 保持同一源码选择规则，供 /repo/files 剔除源码文件，
	// 避免大体积源码重复传输，同时保留未在源码中自定义的自动生成 README.md。
	var codeFiles map[string]string
	if v != nil {
		if len(v.Versions[domain.Code]) > 0 {
			codeFiles = v.Versions[domain.Code][len(v.Versions[domain.Code])-1].Files
		}
		if len(codeFiles) == 0 && len(v.Commits) > 0 {
			if cv := v.Commits[0].Tree[domain.Code]; cv != "" {
				if ver, ok := domain.Find(v.Versions, domain.Code, cv); ok {
					codeFiles = ver.Files
				}
			}
		}
	}
	codePaths := make(map[string]struct{}, len(codeFiles))
	for rawPath := range codeFiles {
		if clean := normalizeRepoFilePath(rawPath); clean != "" {
			codePaths[clean] = struct{}{}
		}
	}

	return unitRepoBundle{
		unit:        unit,
		projectName: projectName,
		projectRepo: projectRepo,
		view:        v,
		allFiles:    allFiles,
		codePaths:   codePaths,
	}, nil
}

// unitRepoFiles 返回交付单元的非源码工程文件（docs/*、prototype/*、specs/*、自动 README.md）及跳转元信息。
// 前端将其与 code.Files 合并后，目录树与同步到 GitLab 的仓库结构逐文件一致。
func (s *Server) unitRepoFiles(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	id := strings.TrimSpace(r.PathValue("id"))
	bundle, err := s.loadUnitRepoBundle(r.Context(), id)
	if err != nil {
		return err
	}
	repoFiles := make(map[string]string, len(bundle.allFiles))
	fileMeta := make(map[string]unitRepoFileMeta, len(bundle.allFiles))
	for p, content := range bundle.allFiles {
		if _, isCode := bundle.codePaths[p]; isCode {
			continue
		}
		repoFiles[p] = content
		fileMeta[p] = classifyUnitRepoFile(p)
	}
	writeJSONGzip(w, r, http.StatusOK, map[string]any{
		"unit":      id,
		"repoFiles": repoFiles,
		"fileMeta":  fileMeta,
	})
	return nil
}

// syncUnitRepo 将单个交付单元的工程文档、交互原型与全部源码同步到对应 Git 仓库。
// 若项目未绑定外部仓库且实例启用了默认托管 GitLab，则按「一个交付单元一个仓库」自动建仓并绑定。
func (s *Server) syncUnitRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Message string `json:"message"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in)
	}
	res, err := s.syncUnitRepoInternal(r.Context(), id, c.Role.String(), strings.TrimSpace(in.Message))
	if err != nil {
		if errors.Is(err, errBadRequest) || errors.Is(err, errNotFound) {
			return err
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) syncUnitRepoInternal(ctx context.Context, unitID, actor, message string) (unitRepoSyncResult, error) {
	return s.syncUnitRepoTarget(ctx, unitID, actor, message, false)
}

func (s *Server) syncUnitRepoTarget(ctx context.Context, unitID, actor, message string, managedOnly bool) (unitRepoSyncResult, error) {
	bundle, err := s.loadUnitRepoBundle(ctx, unitID)
	if err != nil {
		return unitRepoSyncResult{}, err
	}
	unit := bundle.unit
	projectName := bundle.projectName
	projectRepo := unit.SourceRepo(bundle.projectRepo)
	if unit.Repo != nil && unit.Repo.Managed {
		projectRepo = nil
	}
	v := bundle.view
	files := bundle.allFiles
	if len(files) == 0 {
		return unitRepoSyncResult{}, fmt.Errorf("%w：当前单元没有可同步的工程文件或源码", errBadRequest)
	}

	commitNo := ""
	if len(v.Commits) > 0 {
		commitNo = v.Commits[0].No
	}
	if message == "" {
		if commitNo != "" {
			message = fmt.Sprintf("同步交付单元 %s（%s）工程文件与源码", unit.Name, commitNo)
		} else {
			message = fmt.Sprintf("同步交付单元 %s 工程文件与源码", unit.Name)
		}
	}

	// 1) 外部独立仓优先，未绑定单元仓时沿用项目仓的子目录。
	if projectRepo != nil {
		if managedOnly {
			return unitRepoSyncResult{}, store.ErrSnapshotChanged
		}
		if projectRepo.Provider == gitcred.GiteeProvider {
			return unitRepoSyncResult{}, fmt.Errorf("%w：%w", errBadRequest, gitcred.ErrGiteeReadOnly)
		}
		_, baseURL, token, err := s.credentialFor(ctx, projectRepo.CredentialID)
		if err != nil {
			return unitRepoSyncResult{}, err
		}
		ref := scm.Ref{
			Provider: projectRepo.Provider,
			BaseURL:  baseURL,
			Repo:     projectRepo.Repo,
			Token:    token,
		}
		branch := strings.TrimSpace(projectRepo.Branch)
		if branch == "" {
			b, err := scm.DefaultBranch(ctx, scmHTTPClient, ref)
			if err != nil {
				return unitRepoSyncResult{}, err
			}
			branch = b
		}
		if branch == "" {
			return unitRepoSyncResult{}, errors.New("仓库还没有默认分支，无法同步")
		}
		prefixed := make(map[string]string, len(files))
		for p, content := range files {
			prefixed[joinSubdir(projectRepo.Subdir, p)] = content
		}
		sha, err := scm.Commit(ctx, scmHTTPClient, scm.CommitRequest{
			Ref:     ref,
			Branch:  branch,
			Message: message,
			Files:   prefixed,
		})
		if err != nil {
			return unitRepoSyncResult{}, err
		}
		webURL := repoWebURL(projectRepo.Provider, baseURL, projectRepo.Repo)
		payload := map[string]any{
			"unit": unitID, "commit": commitNo, "repoCommit": sha,
			"branch": branch, "provider": projectRepo.Provider, "repo": projectRepo.Repo,
			"webUrl": webURL, "filesCount": len(prefixed), "managed": false,
			"by": actor, "at": nowStamp(),
		}
		if _, err := s.Log.Append(ctx, unitID, store.FactRepoCommitted, actor, payload); err != nil {
			return unitRepoSyncResult{}, err
		}
		s.publish(unitID, store.FactRepoCommitted, map[string]any{"unit": unitID, "repoCommit": sha})
		return unitRepoSyncResult{
			OK:         true,
			Managed:    false,
			Repo:       &store.UnitRepoBinding{Provider: projectRepo.Provider, BaseURL: baseURL, Repo: projectRepo.Repo, WebURL: webURL, Branch: branch},
			Branch:     branch,
			Commit:     commitNo,
			RepoCommit: sha,
			WebURL:     webURL,
			FilesCount: len(prefixed),
			Message:    message,
		}, nil
	}

	// 2) 项目未绑定外部仓库：按「一个交付单元一个仓库」自动托管到默认 GitLab 群组。
	if s.defaultGitLab == nil {
		return unitRepoSyncResult{}, fmt.Errorf("%w：当前项目未绑定外部仓库，且服务端未配置默认托管 GitLab（I3_DEFAULT_GITLAB_URL / I3_DEFAULT_GITLAB_GROUP）", errBadRequest)
	}
	repoBinding, created, err := s.ensureUnitDefaultGitLabRepo(ctx, unit, projectName, actor)
	if err != nil {
		return unitRepoSyncResult{}, err
	}
	branch := strings.TrimSpace(repoBinding.Branch)
	if branch == "" {
		branch = s.defaultGitLab.Branch
	}
	baseURL := strings.TrimSpace(repoBinding.BaseURL)
	if baseURL == "" {
		baseURL = s.defaultGitLab.BaseURL
	}
	sha, err := scm.Commit(ctx, scmHTTPClient, scm.CommitRequest{
		Ref: scm.Ref{
			Provider: "gitlab",
			BaseURL:  baseURL,
			Repo:     repoBinding.Repo,
			Token:    s.defaultGitLab.Token,
		},
		Branch:     branch,
		Message:    message,
		Files:      files,
		ReplaceAll: true,
	})
	if err != nil {
		return unitRepoSyncResult{}, fmt.Errorf("同步到默认 GitLab 仓库失败：%w", err)
	}
	payload := map[string]any{
		"unit": unitID, "commit": commitNo, "repoCommit": sha,
		"branch": branch, "provider": "gitlab", "repo": repoBinding.Repo,
		"webUrl": repoBinding.WebURL, "filesCount": len(files), "managed": true,
		"by": actor, "at": nowStamp(),
	}
	if _, err := s.Log.Append(ctx, unitID, store.FactRepoCommitted, actor, payload); err != nil {
		return unitRepoSyncResult{}, err
	}
	s.publish(unitID, store.FactRepoCommitted, map[string]any{"unit": unitID, "repoCommit": sha, "repo": repoBinding.Repo})
	return unitRepoSyncResult{
		OK:         true,
		Created:    created,
		Managed:    true,
		Repo:       &repoBinding,
		Branch:     branch,
		Commit:     commitNo,
		RepoCommit: sha,
		WebURL:     repoBinding.WebURL,
		FilesCount: len(files),
		Message:    message,
	}, nil
}

// ensureUnitDefaultGitLabRepo 为未绑定仓库的交付单元在默认 GitLab 群组下幂等建仓并落账。
func (s *Server) ensureUnitDefaultGitLabRepo(ctx context.Context, unit store.Unit, projectName, actor string) (store.UnitRepoBinding, bool, error) {
	if unit.Repo != nil && unit.Repo.Provider == "gitlab" && strings.TrimSpace(unit.Repo.Repo) != "" {
		binding := *unit.Repo
		if binding.BaseURL == "" || binding.Managed {
			binding.BaseURL = s.defaultGitLab.BaseURL
		}
		binding.WebURL = strings.TrimRight(binding.BaseURL, "/") + "/" + strings.TrimLeft(binding.Repo, "/")
		if binding.Branch == "" {
			binding.Branch = s.defaultGitLab.Branch
		}
		return binding, false, nil
	}
	cfg := s.defaultGitLab
	desc := fmt.Sprintf("Ginloop 交付单元仓库（单元：%s / %s）", unit.Name, unit.ID)
	if strings.TrimSpace(projectName) != "" {
		desc = fmt.Sprintf("Ginloop 交付单元仓库（项目：%s / 单元：%s / %s）", projectName, unit.Name, unit.ID)
	}
	glProj, err := scm.EnsureGitLabProject(ctx, scmHTTPClient, scm.GitLabProjectRequest{
		BaseURL:       cfg.BaseURL,
		Token:         cfg.Token,
		GroupPath:     cfg.Group,
		Slug:          scm.GitLabRepoSlug(unit.ID),
		Name:          scm.GitLabProjectDisplayName(unit.Name, unit.ID),
		Description:   desc,
		Visibility:    cfg.Visibility,
		DefaultBranch: cfg.Branch,
	})
	if err != nil {
		return store.UnitRepoBinding{}, false, err
	}
	branch := glProj.DefaultBranch
	if branch == "" {
		branch = cfg.Branch
	}
	binding := store.UnitRepoBinding{
		Provider: "gitlab",
		BaseURL:  cfg.BaseURL,
		Repo:     glProj.PathWithNamespace,
		WebURL:   glProj.WebURL,
		Branch:   branch,
		Managed:  true,
	}
	if _, err := s.sharedLog().AppendOp(ctx, unitsLog, "unit/repo/default/"+unit.ID+"/"+binding.Repo,
		store.FactUnitRepoBound, actor, map[string]any{"id": unit.ID, "repo": binding}); err != nil {
		return store.UnitRepoBinding{}, false, err
	}
	s.publish(unit.ID, store.FactUnitRepoBound, map[string]any{"id": unit.ID, "repo": binding.Repo, "webUrl": binding.WebURL})
	return binding, glProj.Created, nil
}

// unitDefaultGitLabProvisionTimeout 约束新建单元后默认托管 GitLab 建仓与首提交的总超时时间。
// 脱离 HTTP 请求取消信号后仍需有界超时，避免远端异常时无限挂起；测试可覆盖此值以验证超时控制。
var unitDefaultGitLabProvisionTimeout = 60 * time.Second

// provisionUnitDefaultGitLab 在新建 PBC 单元后尽力完成默认 GitLab 建仓与首次同步；失败不阻断单元创建。
// 单元登记已在账本落库，因此脱离上游 HTTP 请求的取消信号（如浏览器导航/刷新），改用带独立超时的上下文完成
// 远端建仓、首提交与落账，避免请求中断留下半初始化状态。
func (s *Server) provisionUnitDefaultGitLab(ctx context.Context, unit store.Unit, actor string) (*unitRepoSyncResult, error) {
	if s.defaultGitLab == nil || domain.ParseKind(unit.Kind) != domain.KindPBC {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	provisionCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unitDefaultGitLabProvisionTimeout)
	defer cancel()

	if projectRepo, err := s.projectRepoForProject(provisionCtx, unit.Proj); err == nil && projectRepo != nil {
		return nil, nil
	}
	res, err := s.syncUnitRepoTarget(provisionCtx, unit.ID, actor, fmt.Sprintf("初始化交付单元 %s 工程仓库", unit.Name), true)
	if err != nil {
		slog.Warn("新建单元默认托管 GitLab 建仓/初始化失败（可稍后在界面重试同步）", "unit", unit.ID, "err", err)
		return nil, err
	}
	return &res, nil
}

// onDefaultGitLabDocSyncDone 仅供单测等待异步文档同步完成，生产环境恒为 nil。
var onDefaultGitLabDocSyncDone func(unitID, message string, synced bool, err error)

// TriggerDefaultGitLabDocSync 在 AD / PRD / AT 等工程文档落账后异步将单元工程文档同步到默认托管 GitLab。
// 严守安全红线：仅在 defaultGitLab != nil && projectRepo == nil 且单元无活跃 DAG Worktree 批次时触发，
// 绝不私自直推外部绑定仓库主干；60 秒超时，失败仅记告警日志，绝不阻断主流程。
func (s *Server) TriggerDefaultGitLabDocSync(unitID, actor, message string) {
	unitID = strings.TrimSpace(unitID)
	if s == nil || s.defaultGitLab == nil || unitID == "" {
		return
	}
	hook := onDefaultGitLabDocSyncDone
	if s.unitHasActiveWorktreeBatch(unitID) {
		slog.Info("单元正处于活跃 DAG Worktree 批次中，跳过直推 main 同步工程文档", "unit", unitID, "message", message)
		if hook != nil {
			hook(unitID, message, false, nil)
		}
		return
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "system"
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "同步交付单元工程文档"
	}
	go func() {
		var (
			synced  bool
			syncErr error
		)
		defer func() {
			if hook != nil {
				hook(unitID, msg, synced, syncErr)
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		unit, err := s.registeredUnit(ctx, unitID)
		if err != nil {
			syncErr = err
			slog.Warn("自动同步工程文档跳过：读取交付单元失败", "unit", unitID, "err", err)
			return
		}
		if unit.Deleting || s.isUnitOrProjectDeleting(ctx, unit.ID, unit.Proj) {
			slog.Info("目标单元或项目正在彻底删除中，跳过自动同步工程文档以避免重建 GitLab 仓", "unit", unitID, "proj", unit.Proj)
			return
		}
		if domain.ParseKind(unit.Kind) != domain.KindPBC {
			return
		}
		projectRepo, err := s.projectRepoForProject(ctx, unit.Proj)
		if err != nil {
			syncErr = err
			slog.Warn("自动同步工程文档跳过：读取项目仓库绑定失败", "unit", unitID, "err", err)
			return
		}
		if projectRepo != nil || (unit.Repo != nil && !unit.Repo.Managed) {
			// 项目已绑定外部仓库时，绝不私自直推外部主干，交由显式同步或 AutoPR 流程处理。
			return
		}
		if s.unitHasActiveWorktreeBatch(unitID) {
			slog.Info("单元正处于活跃 DAG Worktree 批次中，跳过直推 main 同步工程文档", "unit", unitID, "message", msg)
			return
		}
		if _, err := s.syncUnitRepoTarget(ctx, unitID, actor, msg, true); err != nil {
			syncErr = err
			slog.Warn("自动同步工程文档到默认托管 GitLab 失败（不影响主业务，可稍后手动重试）", "unit", unitID, "message", msg, "err", err)
			return
		}
		synced = true
	}()
}

func repoWebURL(provider, baseURL, repo string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return ""
	}
	switch provider {
	case "github":
		return "https://github.com/" + repo
	case "gitlab":
		base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if base == "" {
			return ""
		}
		return base + "/" + repo
	case gitcred.GiteeProvider:
		return "https://gitee.com/" + repo
	default:
		return ""
	}
}

// 只在调用 SCM 前解密，读取绑定或判断 AutoPR 不需要令牌。
type effectiveUnitRepo struct {
	*store.RepoBinding
	managed bool
}

func (s *Server) resolveEffectiveUnitRepo(ctx context.Context, id string) (*effectiveUnitRepo, error) {
	u, err := s.registeredUnit(ctx, id)
	if err != nil {
		return nil, err
	}
	if b := u.SourceRepo(nil); b != nil {
		return &effectiveUnitRepo{b, u.Repo.Managed}, nil
	}
	b, err := s.projectRepoForProject(ctx, u.Proj)
	if err != nil || b == nil {
		return nil, err
	}
	return &effectiveUnitRepo{b, false}, nil
}

func (s *Server) unitRepoRef(ctx context.Context, b *effectiveUnitRepo) (scm.Ref, error) {
	ref := scm.Ref{Provider: b.Provider, Repo: b.Repo}
	if b.managed {
		if s.defaultGitLab == nil || b.Provider != "gitlab" {
			return scm.Ref{}, errors.New("默认 GitLab 未配置")
		}
		ref.BaseURL, ref.Token = s.defaultGitLab.BaseURL, s.defaultGitLab.Token
	} else {
		meta, url, token, err := s.credentialFor(ctx, b.CredentialID)
		if err != nil {
			return scm.Ref{}, err
		}
		if meta.Provider != b.Provider {
			return scm.Ref{}, errors.New("凭据与仓库提供方不一致")
		}
		ref.BaseURL, ref.Token = url, token
	}
	return ref, nil
}
