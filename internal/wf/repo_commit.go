package wf

import (
	"context"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// autoCommitRepo 在交付验证通过、写 verified 之前，把这一轮生成的代码提交到
// 项目绑定的 Git 仓库分支（#229）。
//
// 幂等：以 OpID = <步骤>/repo/commit 落一条 project.repo.committed 事实；重放时
// 见到它就不再重复提交。没有绑定仓库、没有代码、没有凭据都跳过（不阻断交付）。
// 但「绑了仓库却提交失败」会返回错误，让人看到并修复——否则页面显示已交付，
// 远端却什么都没发生。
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
	if proj == "" {
		return nil
	}
	projects, err := log.Load(ctx, "projects")
	if err != nil {
		return err
	}
	pv, err := store.ProjectProjects(projects)
	if err != nil {
		return err
	}
	var binding *store.RepoBinding
	for _, p := range pv.Projects {
		if p.ID == proj {
			binding = p.Repo
		}
	}
	if binding == nil {
		return nil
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
	target := branch
	delivery := false
	if binding.AutoPR {
		target = "i3/" + in.PBC + "/" + head.No
		delivery = true
	}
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
		"by": "i3-pipeline", "at": stamp(),
	}
	if delivery {
		// delivery 标记让读回时能区分「这次提交是给评审用的交付分支」，
		// 而不是又一次普通的绑定分支提交。
		payload["delivery"] = true
		payload["base"] = branch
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
