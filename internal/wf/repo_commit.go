package wf

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// autoCommitRepo 负责在验证通过后同步代码到远端仓库：
//   - 若所属项目显式绑定了外部 Git 仓库：沿用既有语义，仅在 AutoPR=true 时推交付分支 i3/<unit>/<commit>（FR-012）；
//   - 若所属项目未绑定外部仓库且实例启用了默认托管 GitLab（一个交付单元一个仓库）：自动建仓并把工程文档、原型与全部源码统一推送到默认分支。
//
// 幂等：以 OpID = <步骤>/repo/commit 落一条 project.repo.committed 事实；重放时见到它就不再重复提交。
func (a *Activities) autoCommitRepo(ctx context.Context, in StepInput, v *store.View, head domain.Commit) error {
	if a.D.Exec == nil {
		// 单测夹具：没有真实执行侧时也没有真实代码，跳过远端提交。
		return nil
	}
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return err
	}
	if store.HasOp(facts, in.OpID+"/repo/commit") {
		return nil
	}
	proj, err := a.unitProject(ctx, in.Input)
	if err != nil {
		return err
	}
	var (
		binding     *store.RepoBinding
		projectName string
	)
	if proj != "" {
		projects, err := log.Load(ctx, "projects")
		if err != nil {
			return err
		}
		pv, err := store.ProjectProjects(projects)
		if err != nil {
			return err
		}
		for _, p := range pv.Projects {
			if p.ID == proj {
				binding = p.Repo
				projectName = p.Name
				break
			}
		}
	}
	if binding == nil {
		// 项目未绑定外部仓库时，若启用了默认托管 GitLab，按「一个交付单元一个仓库」自动托管并同步。
		if a.D.DefaultGitLab == nil {
			return nil
		}
		if in.SkipDirectMainSync || (a.D.ShouldSkipDirectMainSync != nil && a.D.ShouldSkipDirectMainSync(in.PBC, in.ItemID)) {
			slog.Info("该 Story 正在 DAG Worktree 批次中，将经由 PR/Merge Queue 合入 main，跳过直推 main",
				"unit", in.PBC, "story", in.ItemID, "commit", head.No)
			return nil
		}
		return a.autoSyncDefaultGitLab(ctx, log, in, v, head, proj, projectName)
	}
	// 历史绑定省略 autoPr 时也重放为 false；不用仓库凭据也能完成本地交付。
	if !binding.AutoPR {
		return nil
	}
	if binding.Provider == gitcred.GiteeProvider {
		return gitcred.ErrGiteeReadOnly
	}
	files := codeFiles(v, head)
	if len(files) == 0 {
		return nil
	}
	key, err := gitcred.KeyFromEnv()
	if err != nil {
		return fmt.Errorf("项目已绑定 Git 仓库，但无法提交代码：%w", err)
	}
	creds := gitcred.New(log.Client(), log.StateStore(), key)
	sec, err := creds.Load(ctx, binding.CredentialID)
	if err != nil {
		return fmt.Errorf("读取仓库凭据失败：%w", err)
	}
	message := head.Msg
	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf("交付 %s %s", in.PBC, head.No)
	}
	// 绑定没写分支时问仓库要默认分支：Activity 里做网络与时钟以外的判断是许可的，
	// 但默认分支属于仓库的事实，必须现查，不能替它假设 main。
	branch := strings.TrimSpace(binding.Branch)
	ref := scm.Ref{Provider: binding.Provider, BaseURL: sec.BaseURL, Repo: binding.Repo, Token: sec.Token}
	if branch == "" {
		b, err := scm.DefaultBranch(ctx, a.D.RepoClient, ref)
		if err != nil {
			return fmt.Errorf("读取仓库默认分支失败：%w", err)
		}
		branch = b
		if branch == "" {
			return fmt.Errorf("仓库还没有默认分支（空仓库），无法提交")
		}
	}
	// 自动评审开启时，交付提交落到专门的交付分支 i3/<unit>/<commitNo>：
	// 评审要有可比较的差异，直接提交到绑定分支上就没有 PR/MR 可开。
	//
	// 分支命名与 internal/bff/unit_review.go 的 deliveryBranch 必须一致，
	// 两处对不上评审就会指着一条不存在的分支（下游报 422 No commits between）。
	target := "i3/" + in.PBC + "/" + head.No
	sha, err := scm.Commit(ctx, a.D.RepoClient, scm.CommitRequest{
		Ref:     ref,
		Branch:  target,
		Message: message,
		Files:   prefixFiles(binding.Subdir, files),
		// 从绑定分支分叉：交付分支是新分支时，平台需要知道它是从哪长的。
		ForkFrom: branch,
	})
	if err != nil {
		return fmt.Errorf("提交到仓库失败：%w", err)
	}
	payload := map[string]any{
		"id": in.ItemID, "unit": in.PBC, "commit": head.No, "repoCommit": sha,
		"branch": target, "provider": binding.Provider, "repo": binding.Repo,
		"by": "i3-pipeline", "at": stamp(), "delivery": true, "base": branch,
	}
	_, err = log.AppendOp(ctx, in.PBC, in.OpID+"/repo/commit", store.FactRepoCommitted, "i3-pipeline", payload)
	return err
}

// autoSyncDefaultGitLab 在未配置外部 Git 仓库时，将交付单元的工程文档、原型与源码
// 统一同步到默认托管 GitLab 群组下该单元的独立仓库。
func (a *Activities) autoSyncDefaultGitLab(
	ctx context.Context,
	log *store.Store,
	in StepInput,
	v *store.View,
	head domain.Commit,
	proj, projectName string,
) error {
	cfg := a.D.DefaultGitLab
	reg := log
	if reg.Prefix() != "" {
		reg = reg.Shared()
	}
	unitFacts, err := reg.Load(ctx, "units")
	if err != nil {
		return err
	}
	uv, err := store.ProjectUnits(unitFacts)
	if err != nil {
		return err
	}
	unit := store.Unit{ID: in.PBC, Name: v.Name, Kind: v.Kind, Proj: proj}
	for _, u := range uv.Units {
		if u.ID == in.PBC {
			unit = u
			break
		}
	}
	if unit.Proj == "" {
		unit.Proj = proj
	}
	var brd *store.BRDView
	if unit.Proj != "" {
		brd, _ = store.ProjectBRD(unitFacts, unit.Proj)
	}

	var repoBinding store.UnitRepoBinding
	if unit.Repo != nil && unit.Repo.Provider == "gitlab" && unit.Repo.Repo != "" {
		repoBinding = *unit.Repo
	} else {
		glProj, err := scm.EnsureGitLabProject(ctx, a.D.RepoClient, scm.GitLabProjectRequest{
			BaseURL:       cfg.BaseURL,
			Token:         cfg.Token,
			GroupPath:     cfg.Group,
			Slug:          scm.GitLabRepoSlug(unit.ID),
			Name:          scm.GitLabProjectDisplayName(unit.Name, unit.ID),
			Description:   fmt.Sprintf("Ginloop 交付单元仓库（项目：%s / 单元：%s）", projectName, unit.Name),
			Visibility:    cfg.Visibility,
			DefaultBranch: cfg.Branch,
		})
		if err != nil {
			return fmt.Errorf("准备默认 GitLab 仓库失败：%w", err)
		}
		branch := glProj.DefaultBranch
		if branch == "" {
			branch = cfg.Branch
		}
		repoBinding = store.UnitRepoBinding{
			Provider: "gitlab",
			BaseURL:  cfg.BaseURL,
			Repo:     glProj.PathWithNamespace,
			WebURL:   glProj.WebURL,
			Branch:   branch,
			Managed:  true,
		}
		_, _ = reg.AppendOp(ctx, "units", "unit/repo/default/"+unit.ID+"/"+repoBinding.Repo,
			store.FactUnitRepoBound, "i3-pipeline", map[string]any{"id": unit.ID, "repo": repoBinding})
	}

	var projectMacroAD *store.ADDesignRunView
	if unit.Proj != "" {
		if designFacts, derr := reg.Load(ctx, store.ADDesignLedger); derr == nil {
			if runs, rerr := store.ProjectADDesignRuns(designFacts, unit.Proj); rerr == nil && runs != nil {
				for i := len(runs.Runs) - 1; i >= 0; i-- {
					rv := &runs.Runs[i]
					if rv.State == domain.ADDesignStateDone && !rv.Voided && rv.Design != nil &&
						domain.ADDesignIsProjectRun(rv.Run.Scope, rv.Run.Mode) {
						cp := *rv
						projectMacroAD = &cp
						break
					}
				}
			}
		}
	}

	files := store.BuildUnitRepoFiles(store.UnitRepoBundleInput{
		ProjectName:    projectName,
		Unit:           unit,
		BRD:            brd,
		View:           v,
		ProjectMacroAD: projectMacroAD,
		ReadPrototype:  a.D.ReadPrototype,
	})
	if len(files) == 0 {
		return nil
	}
	branch := strings.TrimSpace(repoBinding.Branch)
	if branch == "" {
		branch = cfg.Branch
	}
	baseURL := strings.TrimSpace(repoBinding.BaseURL)
	if baseURL == "" {
		baseURL = cfg.BaseURL
	}
	message := strings.TrimSpace(head.Msg)
	if message == "" {
		message = fmt.Sprintf("同步交付单元 %s（%s）工程文件与源码", unit.Name, head.No)
	}
	sha, err := scm.Commit(ctx, a.D.RepoClient, scm.CommitRequest{
		Ref: scm.Ref{
			Provider: "gitlab",
			BaseURL:  baseURL,
			Repo:     repoBinding.Repo,
			Token:    cfg.Token,
		},
		Branch:  branch,
		Message: message,
		Files:   files,
	})
	if err != nil {
		return fmt.Errorf("同步到默认 GitLab 仓库失败：%w", err)
	}
	payload := map[string]any{
		"id": in.ItemID, "unit": in.PBC, "commit": head.No, "repoCommit": sha,
		"branch": branch, "provider": "gitlab", "repo": repoBinding.Repo,
		"webUrl": repoBinding.WebURL, "filesCount": len(files), "managed": true,
		"by": "i3-pipeline", "at": stamp(),
	}
	_, err = log.AppendOp(ctx, in.PBC, in.OpID+"/repo/commit", store.FactRepoCommitted, "i3-pipeline", payload)
	return err
}

// unitProject 解析工作项所属项目：优先用工作流快照，旧实例回登记账本读。
func (a *Activities) unitProject(ctx context.Context, in Input) (string, error) {
	if in.Unit != nil && in.Unit.Proj != "" {
		return in.Unit.Proj, nil
	}
	reg := a.logOf(in)
	if reg.Prefix() != "" {
		reg = reg.Shared()
	}
	facts, err := reg.Load(ctx, "units")
	if err != nil {
		return "", err
	}
	uv, err := store.ProjectUnits(facts)
	if err != nil {
		return "", err
	}
	for _, u := range uv.Units {
		if u.ID == in.PBC {
			return u.Proj, nil
		}
	}
	if u, ok := uv.Removed[in.PBC]; ok {
		return u.Proj, nil
	}
	return "", nil
}

func prefixFiles(subdir string, files map[string]string) map[string]string {
	subdir = strings.Trim(subdir, "/")
	if subdir == "" {
		return files
	}
	out := make(map[string]string, len(files))
	for path, content := range files {
		out[subdir+"/"+strings.TrimLeft(path, "/")] = content
	}
	return out
}
