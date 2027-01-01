package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 晋级（Gitee #IL2RJ0）：把一个已经上线在低环境里的批次整批推到更高一档环境。
//
// 与「发布」的区别只有一处：锁定清单从哪来。发布锁的是每个单元 HEAD 上的 tag；
// 晋级锁的是**来源批次里已经锁过的** tag / commit / digest——晋级不是「重新取一次版本」，
// 而是「把这批已经验收过的字节原样搬到另一档」。所以：
//   - 不允许把来源批次以外的单元塞进来（units 只能是来源批次的子集）；
//   - 不允许来源批次不是 active（已经回滚/失败的批次没有「正在跑的这一版」可搬）；
//   - 落地仍然走 release 的那两套（远端 SSH / 本机进程），失败整批收回，不复制部署代码。
//
// 闸门按落地环境重判：晋级到预发/生产时同样要过 Git 评审（与 release 同一判据），
// 否则「晋级」就成了绕过生产闸门的后门。

type advanceInput struct {
	DeployMode string   `json:"deployMode"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Units      []string `json:"units"`
	Note       string   `json:"note"`
}

func (s *Server) advance(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	proj := r.PathValue("id")
	var in advanceInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.From, in.To = strings.TrimSpace(in.From), strings.TrimSpace(in.To)
	if in.From == "" {
		return fmt.Errorf("%w：缺少来源批次 from", errBadRequest)
	}
	targets, err := s.resolveProjectReleaseEnvs(r.Context(), proj)
	if err != nil {
		return err
	}
	cfg, enabled := targets.lookup(in.To)
	r = withReleaseTarget(r, cfg)
	if !enabled {
		return fmt.Errorf("%w：目标环境只能是 %s", errBadRequest, strings.Join(targets.names, " / "))
	}
	// 高风险动作单独授权门禁（Gitee #IL2RJ6）：晋级到生产同样需要生产发布单独授权，
	// 未授权时 403 且不落任何账本事实，防止通过晋级绕过生产授权。
	if cfg.Production() {
		if err := s.requireProdRelease(r.Context(), c, proj); err != nil {
			return err
		}
	}
	if err := s.requireProject(r.Context(), proj); err != nil {
		return err
	}
	rv, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	var src *store.ReleaseBatch
	for i := range rv.Batches {
		if rv.Batches[i].ID == in.From && rv.Batches[i].Proj == proj {
			src = &rv.Batches[i]
		}
	}
	if src == nil {
		return fmt.Errorf("%w：批次 %s 不存在", errNotFound, in.From)
	}
	if src.Env == in.To {
		return fmt.Errorf("%w：批次 %s 已经在 %s，不能晋级到同一个环境", errBadRequest, src.ID, src.Env)
	}
	if src.Status != "active" {
		return fmt.Errorf("%w：批次 %s 当前状态是 %s，只有 active 的批次能晋级", errBadRequest, src.ID, releaseStatusText(src.Status))
	}
	if rank, ok := targets.rank(in.To); ok {
		if srcRank, sok := targets.rank(src.Env); sok && rank <= srcRank {
			// 晋级只能往上报：往低环境搬属于「回退」，那件事该用发布或回滚，账本上才好区分。
			return fmt.Errorf("%w：只能晋级到更高级的环境（%s 在 %s 之前）", errBadRequest, in.To, src.Env)
		}
	}

	locked, err := lockFromBatch(*src, in.Units)
	if err != nil {
		return err
	}

	byID, err := s.projectUnits(r.Context(), proj)
	if err != nil {
		return err
	}
	// builtBy 只用于「产物找不到」时点名 digest 出自哪条构建事实（#52）。
	// 评审闸门之外也要算：本机进程部署失败的那条错误同样该说得出处。
	builtBy := map[string]string{}
	for _, u := range locked {
		facts, err := s.Log.Load(r.Context(), u.ID)
		if err != nil {
			return err
		}
		for _, f := range facts {
			if f.Type != store.FactBuildSucceeded {
				continue
			}
			var p struct {
				Digest string `json:"digest"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.Digest == u.Digest {
				builtBy[u.ID] = fmt.Sprintf("build.succeeded seq=%d · actor=%s · %s", f.Seq, f.Actor, f.At)
			}
		}
	}

	// 闸门与 release 同一判据：晋级到预发/生产要过 Git 评审；评审证据缺了就不发。
	requireGitReview := cfg.Production() || cfg.Tier == "staging" || in.To == "预发" || s.strictTestReleases
	if requireGitReview {
		uv, err := s.loadUnits(r.Context())
		if err != nil {
			return err
		}
		snapshots := map[string]releaseReviewSnapshot{}
		for _, u := range locked {
			reg, ok := byID[u.ID]
			if !ok {
				return fmt.Errorf("%w：单元 %s 不属于项目 %s", errBadRequest, u.ID, proj)
			}
			if domain.ParseKind(reg.Kind) == domain.KindAgent && !u.Binary && u.Execution == nil {
				// 纯定义交付沿用 Agent 的闸：没有可部署字节，也就没有 Git 评审可核。
				continue
			}
			facts, err := s.Log.Load(r.Context(), u.ID)
			if err != nil {
				return err
			}
			v, err := store.Project(u.ID, facts)
			if err != nil {
				return err
			}
			commit, files, ok := releaseLockedCommit(v, u)
			if !ok {
				return fmt.Errorf("%w：%s 锁定的版本 %s 在账本里找不到对应提交，无法核对评审", errBadRequest, u.Name, u.Commit)
			}
			boundary, err := store.BacklogSourceBoundary(reg, facts)
			if err != nil {
				return err
			}
			current := facts[boundary:]
			if reg.ScopeStartSeq > 0 && boundary == 0 {
				current = nil
			}
			snapshots[u.ID] = releaseReviewSnapshot{commit: commit, files: files, facts: current, seq: len(facts)}
		}
		if len(snapshots) > 0 {
			block, err := s.verifyReleaseGitReviews(r.Context(), proj, in.To, uv.Seq, locked, snapshots)
			if err != nil {
				return err
			}
			if block != nil {
				writeJSON(w, http.StatusBadRequest, block)
				return nil
			}
		}
	}

	mode := jointMode(in.To, in.DeployMode)
	if cfg.ID != "" {
		mode = cfg.DeployMode
	} else if mode == "" && src.Remote.Joint() {
		mode = src.Remote.DeployMode
	}
	if mode == "helm" || mode == "compose" {
		if !src.Remote.Joint() || len(locked) != len(src.Units) {
			return fmt.Errorf("%w：联合晋级需要完整锁定镜像批次", errBadRequest)
		}
		// 保留本轮重验的目标环境 Git 证据，不能被来源批次的旧评审覆盖。
		reviewed := map[string]*store.ReleaseGitReview{}
		for _, u := range locked {
			reviewed[u.ID] = u.GitReview
		}
		locked, _ = lockFromBatch(*src, nil)
		for i := range locked {
			locked[i].GitReview = reviewed[locked[i].ID]
		}
		return s.executeJoint(w, r, store.ReleaseBatch{Proj: proj, Env: in.To, Mode: "full", By: string(c.Role), Units: locked, SourceBatch: src.ID}, mode, byID)
	}
	if mode != "" && !(cfg.ID != "" && (mode == "local" || mode == "ssh")) {
		return fmt.Errorf("%w：未知晋级部署模式", errBadRequest)
	}
	t, err := s.projectSSH(r.Context(), in.To, false)
	if err != nil {
		return err
	}
	if t != nil && t.includes(in.To, locked) {
		view, err := s.executeSSHSITRelease(r, c, proj, in.To, "full", locked, builtBy, byID, src.ID)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, view)
		return nil
	}
	if cfg.DeployMode == "ssh" {
		return errBadRequest
	}
	if cfg.ID == "" && s.gitLabSIT.includes(in.To, locked) {
		// GitLab 链路只做 SIT（它本来就是 GitLab 的 SIT 流水线）。这里要说清是「这条链路不支持」，
		// 而不是让人以为是自己把 UAT 配错了。
		return fmt.Errorf("%w：环境 %s 没有可用的远端目标——GitLab 发布链路只支持 SIT；要用本机进程部署，请在环境变量里配好 I3_SSH_%s_*", errBadRequest, in.To, envVarSegment(in.To))
	}
	if s.Pipe == nil {
		return fmt.Errorf("%w：环境 %s 没有远端目标，执行侧也未接入，无法本机进程部署", errBadRequest, in.To)
	}
	// 晋级不分批：它搬的是来源批次已经锁过的整份字节，一次到位（#IL2RJ2 只给「发布」加了分批）。
	view, err := s.executeLocalRelease(r, c, proj, in.To, "full", nil, locked, builtBy, byID, src.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, view)
	return nil
}

// lockFromBatch 从来源批次里取出要晋级的锁定清单。
//
// units 为空 = 整批晋级；给了就是子集。任何不在来源批次里的单元一律拒绝：
// 晋级不是一次新的发布，「顺手多带一个」会让账本上的 SourceBatch 变成一句假话。
func lockFromBatch(src store.ReleaseBatch, units []string) ([]store.ReleaseUnit, error) {
	byID := make(map[string]store.ReleaseUnit, len(src.Units))
	for _, u := range src.Units {
		byID[u.ID] = u
	}
	if len(units) == 0 {
		out := make([]store.ReleaseUnit, 0, len(src.Units))
		for _, u := range src.Units {
			out = append(out, advanceUnit(u))
		}
		return out, nil
	}
	seen := map[string]bool{}
	out := make([]store.ReleaseUnit, 0, len(units))
	for _, id := range units {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		u, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w：单元 %s 不在来源批次 %s 里，晋级只能用来源批次锁过的单元", errBadRequest, id, src.ID)
		}
		out = append(out, advanceUnit(u))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w：至少选一个来源批次里的单元", errBadRequest)
	}
	return out, nil
}

// advanceUnit 复制一个锁定单元，抹掉「上一档的运行时痕迹」：
// 地址、运行时 ID、状态与浏览器入口都属于来源环境的那一个进程，不能跟着搬到新环境。
// tag / commit / digest / Execution 原样保留——这正是「锁的是同一批字节」。
func advanceUnit(u store.ReleaseUnit) store.ReleaseUnit {
	return store.ReleaseUnit{
		ID: u.ID, Name: u.Name, Kind: u.Kind, AgentID: u.AgentID,
		Tag: u.Tag, Commit: u.Commit, Digest: u.Digest,
		Binary: u.Binary, Execution: u.Execution, GitReview: u.GitReview,
		ImageRef: u.ImageRef, ImageDigest: u.ImageDigest, ManifestDigest: u.ManifestDigest, DeployOrder: u.DeployOrder,
	}
}

// releaseLockedCommit 在单元账本里找回与锁定清单完全一致的提交（tag + commit + digest 三项都要对上）。
func releaseLockedCommit(v *store.View, u store.ReleaseUnit) (domain.Commit, map[string]string, bool) {
	for _, c := range v.Commits {
		if c.No != u.Commit || c.Tag != u.Tag {
			continue
		}
		code, _ := domain.Find(v.Versions, domain.Code, c.Tree[domain.Code])
		return c, code.Files, true
	}
	return domain.Commit{}, nil, false
}

func validReleaseEnv(env string) bool {
	for _, e := range ReleaseEnvs {
		if e == env {
			return true
		}
	}
	return false
}

// releaseEnvRank 是环境的高低顺序，与 ReleaseEnvs 一致：越靠后越高。
func releaseEnvRank(env string) (int, bool) {
	for i, e := range ReleaseEnvs {
		if e == env {
			return i, true
		}
	}
	return 0, false
}

// envVarSegment 把环境名换成环境变量里的那一段：预发 → STAGING，生产 → PRODUCTION。
func envVarSegment(env string) string {
	switch env {
	case "预发":
		return "STAGING"
	case "生产":
		return "PRODUCTION"
	default:
		return env
	}
}
