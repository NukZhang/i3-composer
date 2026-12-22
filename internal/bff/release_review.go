package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

type releaseReviewSnapshot struct {
	commit domain.Commit
	files  map[string]string
	facts  []store.Fact
	seq    int
}

type releaseReviewBlock struct {
	Error string      `json:"error"`
	Unit  string      `json:"unit"`
	Gate  domain.Gate `json:"gate"`
}

var fullGitSHA = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// verifyReleaseGitReviews 是预发/生产（及开启严格测试门禁时的 SIT/UAT）的强制 Git 评审门禁。
//
// 处置口径与 docs/glossary.md、docs/EXECUTION.md 保持一致：
//   - 项目未绑定仓库：前置条件明确未满足（OK=false, Unknown=false），直接报「未绑定仓库」，不归入「判不了」；
//   - 已绑定仓库但评审证据缺失或远端读回不可用：属于强制安全门禁「判不了」（OK=false, Unknown=true），
//     安全优先阻塞发布，整批保留原发布状态、不落批次。
func (s *Server) verifyReleaseGitReviews(ctx context.Context, proj, env string, unitsSeq int, units []store.ReleaseUnit, snapshots map[string]releaseReviewSnapshot) (*releaseReviewBlock, error) {
	projects, err := s.loadProjects(ctx)
	if err != nil {
		return nil, err
	}
	var binding *store.RepoBinding
	for _, p := range projects.Projects {
		if p.ID == proj {
			binding = p.Repo
			break
		}
	}
	// 项目压根没绑定仓库时，这是明确的前置条件缺失（不是「Git 评审判不了」）。
	// 直接点名「未绑定仓库」并阻止本次发布，避免绕进「无法读取仓库、凭据或目标分支」（Gitee #IL3GBO B12）。
	if binding == nil || strings.TrimSpace(binding.Repo) == "" {
		firstUnit := ""
		for _, u := range units {
			if _, needsReview := snapshots[u.ID]; needsReview {
				firstUnit = u.ID
				break
			}
		}
		detail := fmt.Sprintf("未绑定仓库，预发/生产不可用（当前目标环境：%s）；请先在项目配置中绑定 Git 仓库并完成 PR/MR 合并评审", env)
		errMsg := fmt.Sprintf("项目 %s 未绑定仓库，预发/生产不可用（当前目标环境：%s）；请先绑定 Git 仓库并完成评审后再发布", proj, env)
		if env != "预发" && env != "生产" {
			detail = fmt.Sprintf("未绑定仓库，当前已开启严格评审门禁，%s 不可用；请先在项目配置中绑定 Git 仓库并完成 PR/MR 合并评审", env)
			errMsg = fmt.Sprintf("项目 %s 未绑定仓库，当前已开启严格评审门禁，%s 不可用；请先绑定 Git 仓库并完成评审后再发布", proj, env)
		}
		return &releaseReviewBlock{
			Error: errMsg,
			Unit:  firstUnit,
			Gate:  domain.Gate{Key: "git-review", Label: "Git 评审", OK: false, Unknown: false, Detail: detail},
		}, nil
	}
	// 外部慢请求不能无限等待。读回失败仍按准入前置未满足处理，不沿用缓存。
	gitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var ref scm.Ref
	var base string
	if binding != nil && binding.Provider != gitcred.GiteeProvider {
		meta, baseURL, token, err := s.credentialFor(ctx, binding.CredentialID)
		if err == nil && meta.Provider == binding.Provider {
			ref = scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}
			base = baseBranchName(binding)
			if base == "" {
				base, _ = scm.DefaultBranch(gitCtx, scmHTTPClient, ref)
			}
		}
	}

	for i := range units {
		unit := &units[i]
		snapshot, needsReview := snapshots[unit.ID]
		if !needsReview {
			continue
		}
		reviews, err := store.ProjectReviews(unit.ID, snapshot.facts)
		if err != nil {
			return nil, err
		}
		var subdir string
		if binding != nil {
			subdir = binding.Subdir
		}
		reviewRef, reviewBase, giteeRepoID, giteeSource := ref, base, int64(0), ""
		if binding != nil && binding.Provider == gitcred.GiteeProvider {
			reviewRef.Provider = binding.Provider
			head := deliveryBranch(unit.ID, unit.Commit)
			if s.giteeWrite.authorizesReview(proj, head, *binding) {
				// 和发起、刷新共用活动项目和当前绑定的账本校验。
				facts, _, _, stateErr := s.giteeCommitProjectState(gitCtx, proj, *binding)
				if stateErr == nil {
					if len(facts) != projects.Seq {
						return nil, store.ErrSnapshotChanged
					}
					if req, err := s.giteeReviewRequest(gitCtx, proj, head, *binding); err == nil {
						reviewRef, reviewBase, giteeRepoID = req.Ref, req.Base, req.GiteeRepoID
						giteeSource = s.giteeWrite.reviewSource(facts, *binding)
					}
				}
			}
		}
		evidence, gate := verifyReleaseGitReview(gitCtx, reviewRef, reviewBase, subdir, s.Log.Prefix(), proj, giteeRepoID, giteeSource, *unit, snapshot, reviews.Refs)
		if !gate.OK {
			detail := gate.Detail
			if gate.Unknown {
				detail = "判不了：" + detail
			}
			return &releaseReviewBlock{
				Error: fmt.Sprintf("单元 %s（%s）的 Git 评审%s", unit.ID, unit.Tag, detail),
				Unit:  unit.ID, Gate: gate,
			}, nil
		}
		unit.GitReview = evidence
	}

	// 远端校验期间若有新 HEAD、换绑或登记变动，要求整批重读。批次写入仍走原有 CAS。
	for _, unit := range units {
		if snapshot, ok := snapshots[unit.ID]; ok {
			if err := checkReleaseSnapshot(ctx, s.Log, unit.ID, snapshot.seq); err != nil {
				return nil, err
			}
		}
	}
	if err := checkReleaseSnapshot(ctx, s.Log, projectsLog, projects.Seq); err != nil {
		return nil, err
	}
	return nil, checkReleaseSnapshot(ctx, s.sharedLog(), unitsLog, unitsSeq)
}

func checkReleaseSnapshot(ctx context.Context, log *store.Store, stream string, seq int) error {
	facts, err := log.Load(ctx, stream)
	if err != nil {
		return err
	}
	if len(facts) != seq {
		return fmt.Errorf("%w：核对 Git 评审期间发布输入已更新，请刷新后重试", store.ErrSnapshotChanged)
	}
	return nil
}

func verifyReleaseGitReview(ctx context.Context, ref scm.Ref, base, subdir, prefix, project string, giteeRepoID int64, giteeSource string, unit store.ReleaseUnit, snapshot releaseReviewSnapshot, reviews []store.ReviewRef) (*store.ReleaseGitReview, domain.Gate) {
	gate := domain.Gate{Key: "git-review", Label: "Git 评审", Unknown: true}
	if !snapshot.pinsTag(unit.Tag) {
		gate.Detail = "缺少 tag 固化的提交树或构建摘要，请对当前交付重新打 tag 并评审"
		return nil, gate
	}
	if ref.Provider == gitcred.GiteeProvider && giteeRepoID == 0 {
		gate.Detail = "Gitee 交付评审缺少当前项目、仓库与分支的授权"
		return nil, gate
	}
	if ref.Repo == "" || base == "" {
		gate.Detail = "无法读取已绑定仓库的凭据或目标分支"
		return nil, gate
	}
	head := deliveryBranch(unit.ID, unit.Commit)
	var recorded *store.ReviewRef
	for i := range reviews {
		r := &reviews[i]
		if r.Tag != unit.Tag || r.Commit != unit.Commit || r.Provider != ref.Provider || r.Repo != ref.Repo ||
			r.Head != head || r.Base != base || r.Number == "" || r.URL == "" {
			continue
		}
		if recorded != nil {
			gate.Detail = "存在多条当前交付的评审记录，请在 Git 仓库核对"
			return nil, gate
		}
		recorded = r
	}
	if recorded == nil {
		gate.Detail = "缺少当前仓库和交付版本的评审记录，请发起 PR/MR 或核对评审绑定"
		return nil, gate
	}
	if giteeRepoID != 0 && (recorded.Project != project || recorded.RepoID != giteeRepoID ||
		!fullGitSHA.MatchString(giteeSource) || !strings.EqualFold(recorded.HeadSHA, giteeSource)) {
		gate.Detail = "Gitee 评审与当前项目绑定下的源提交回执不符"
		return nil, gate
	}
	rv, err := scm.GetReview(ctx, scmHTTPClient, scm.ReviewRef{Ref: ref, Number: recorded.Number, GiteeRepoID: giteeRepoID})
	if err != nil {
		gate.Detail = "读回失败，请检查 Git 仓库访问后重试"
		return nil, gate
	}
	marker := deliveryReviewMarker(prefix, unit.ID, unit.Tag, snapshot.commit)
	if rv.Number != recorded.Number || rv.URL != recorded.URL || !rv.MatchesDelivery(head, base, marker) ||
		(giteeRepoID != 0 && !strings.EqualFold(rv.HeadSHA, recorded.HeadSHA)) {
		gate.Detail = "读回的仓库、分支或交付标识与当前版本不符"
		return nil, gate
	}
	if !rv.MergeKnown || rv.State == "unknown" || (rv.State == "merged" && !rv.Merged) {
		gate.Detail = "缺少可确认的 Git 合并结论"
		return nil, gate
	}
	if rv.State != "merged" || !rv.Merged {
		gate.Unknown = false
		gate.Detail = "尚未合并，请在 Git 仓库完成评审"
		if rv.State == "closed" {
			gate.Detail = "已关闭且未合并，请在 Git 仓库核对"
		}
		return nil, gate
	}
	if !fullGitSHA.MatchString(rv.HeadSHA) || len(snapshot.files) == 0 {
		gate.Detail = "缺少可核对的评审源提交或交付源码"
		return nil, gate
	}
	path, err := compareDeliveryCode(ctx, ref, subdir, rv.HeadSHA, snapshot.files)
	if err != nil {
		gate.Detail = "无法读取评审源提交上的交付源码，请检查 Git 仓库访问后重试"
		return nil, gate
	}
	if path != "" {
		gate.Unknown = false
		gate.Detail = fmt.Sprintf("源码 %s 与 tag 锁定的交付不一致", path)
		return nil, gate
	}
	return &store.ReleaseGitReview{
		Provider: ref.Provider, Repo: ref.Repo, Number: rv.Number, URL: rv.URL,
		Base: rv.Base, HeadSHA: rv.HeadSHA, State: rv.State, CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}, domain.Gate{Key: gate.Key, Label: gate.Label, OK: true}
}

func (s releaseReviewSnapshot) pinsTag(tag string) bool {
	// 旧投影可能用同一提交后续构建的 digest 覆盖 HEAD。用打 tag 当时的原始证据核对。
	h := s.commit
	for i := len(s.facts) - 1; i >= 0; i-- {
		f := s.facts[i]
		if f.Type != store.FactTagCreated {
			continue
		}
		var p struct {
			Tag     string `json:"tag"`
			Commit  string `json:"commit"`
			TreeSHA string `json:"treeSha"`
			Digest  string `json:"digest"`
		}
		if json.Unmarshal(f.Payload, &p) == nil && p.Tag == tag {
			return h.TreeSHA != "" && p.Commit == h.No && p.TreeSHA == h.TreeSHA && p.Digest == h.Digest
		}
	}
	return false
}
