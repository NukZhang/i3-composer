package bff

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

var errDeletingConflict = errors.New("目标正在彻底删除清理中，禁止写入")

// DeletePlanUnit 是预检清单中的交付单元摘要。
type DeletePlanUnit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// DeleteRepoItem 描述待删除（托管）或仅解绑（外部）的关联代码仓库。
type DeleteRepoItem struct {
	Scope    string `json:"scope,omitempty"` // project | assembly | unit
	UnitID   string `json:"unitId,omitempty"`
	UnitName string `json:"unitName,omitempty"`
	Provider string `json:"provider"`
	Repo     string `json:"repo"`
	WebURL   string `json:"webUrl,omitempty"`
	Managed  bool   `json:"managed"`
	Note     string `json:"note,omitempty"`
}

// DeleteRuntimeItem 描述将被自动停止的本机运行进程。
type DeleteRuntimeItem struct {
	UnitID string `json:"unitId"`
	Env    string `json:"env"`
	URL    string `json:"url,omitempty"`
	PID    int    `json:"pid,omitempty"`
}

// DeleteBlueprintDep 描述与被删单元相关的跨 PBC 蓝图依赖边。
type DeleteBlueprintDep struct {
	From     string `json:"from"`
	FromName string `json:"fromName"`
	To       string `json:"to"`
	ToName   string `json:"toName"`
	Via      string `json:"via,omitempty"`
}

// DeleteActiveRelease 描述阻止直接删除的远端活跃发布批次。
type DeleteActiveRelease struct {
	BatchID   string   `json:"batchId"`
	Env       string   `json:"env"`
	Mode      string   `json:"mode,omitempty"`
	Provider  string   `json:"provider,omitempty"`
	PublicURL string   `json:"publicUrl,omitempty"`
	Units     []string `json:"units,omitempty"`
}

// DeletePlan 是只读预检接口 GET /api/{projects|units}/{id}/delete-plan 的权威回执。
// 删除目标仓库清单 100% 由服务端从权威账本现算，绝不信任前端传入路径（宪法 V）。
type DeletePlan struct {
	TargetType                string                         `json:"targetType"` // project | unit
	TargetID                  string                         `json:"targetId"`
	TargetName                string                         `json:"targetName"`
	ProjectID                 string                         `json:"projectId"`
	ProjectName               string                         `json:"projectName,omitempty"`
	CreatedSeq                int                            `json:"createdSeq,omitempty"`
	Blocked                   bool                           `json:"blocked"`
	BlockReason               string                         `json:"blockReason,omitempty"`
	SharedBlocked             bool                           `json:"sharedBlocked,omitempty"`
	Deleting                  bool                           `json:"deleting,omitempty"`
	ExistingJob               *DeleteJob                     `json:"existingJob,omitempty"`
	Units                     []DeletePlanUnit               `json:"units"`
	ManagedRepos              []DeleteRepoItem               `json:"managedRepos"`
	ExternalRepos             []DeleteRepoItem               `json:"externalRepos"`
	RunningProcesses          []DeleteRuntimeItem            `json:"runningProcesses"`
	DockerContainers          []pipeline.DockerUnitContainer `json:"dockerContainers"`
	ActiveWorkflows           []string                       `json:"activeWorkflows"`
	IncomingDeps              []DeleteBlueprintDep           `json:"incomingDeps"`
	OutgoingDeps              []DeleteBlueprintDep           `json:"outgoingDeps"`
	ActiveRemoteReleases      []DeleteActiveRelease          `json:"activeRemoteReleases"`
	SessionCount              int                            `json:"sessionCount"`
	WebhookCount              int                            `json:"webhookCount"`
	ProjectMCPTokenCount      int                            `json:"projectMcpTokenCount"`
	CrossProjectMCPTokenCount int                            `json:"crossProjectMcpTokenCount"`
	PortalEnvCount            int                            `json:"portalEnvCount"`
	HasAssemblyRepo           bool                           `json:"hasAssemblyRepo,omitempty"`
	AssemblyRepoNotice        string                         `json:"assemblyRepoNotice,omitempty"`
}

// DeleteStep 描述两阶段持久化清理状态机中的单个幂等步骤。
type DeleteStep struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // cancel_jobs | stop_runtime | delete_repo | clean_dirs | finalize_ledger | cas_gc
	Label    string `json:"label"`
	Resource string `json:"resource,omitempty"`
	Status   string `json:"status"` // pending | running | done | skipped | failed
	Detail   string `json:"detail,omitempty"`
	Error    string `json:"error,omitempty"`
	Attempts int    `json:"attempts"`
}

// DeleteJob 持久化于 Dapr State KV（deljob:project:<id> / deljob:unit:<id>），支持断点恢复与一键重试。
type DeleteJob struct {
	JobID         string       `json:"jobId"`
	TargetType    string       `json:"targetType"`
	TargetID      string       `json:"targetId"`
	TargetName    string       `json:"targetName"`
	ProjectID     string       `json:"projectId,omitempty"`
	Actor         string       `json:"actor"`
	StartedAt     string       `json:"startedAt"`
	UpdatedAt     string       `json:"updatedAt"`
	Status        string       `json:"status"` // running | failed | completed
	Error         string       `json:"error,omitempty"`
	Steps         []DeleteStep `json:"steps"`
	DeletedRepos  []string     `json:"deletedRepos,omitempty"`
	UnlinkedRepos []string     `json:"unlinkedRepos,omitempty"`
	PurgedUnits   []string     `json:"purgedUnits,omitempty"`
	ClearedEdges  int          `json:"clearedEdges,omitempty"`
}

type deleteRequestBody struct {
	ConfirmName             string `json:"confirmName"`
	ConfirmDeleteRepos      bool   `json:"confirmDeleteRepos"`
	ForceSkipFailedExternal bool   `json:"forceSkipFailedExternal"`
	CreatedSeq              int    `json:"createdSeq"`
}

func deleteJobStateKey(s *Server, targetType, targetID string) string {
	return s.Log.Ledger("deljob:" + targetType + ":" + targetID)
}

func newDeleteJobID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "del-" + hex.EncodeToString(b[:])
}

func (s *Server) loadDeleteJob(ctx context.Context, targetType, targetID string) (*DeleteJob, error) {
	if s == nil || s.Dapr == nil || s.Log == nil || strings.TrimSpace(targetID) == "" {
		return nil, nil
	}
	raw, _, err := s.Dapr.GetState(ctx, s.Log.StateStore(), deleteJobStateKey(s, targetType, targetID))
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var job DeleteJob
	if err := json.Unmarshal(raw, &job); err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *Server) saveDeleteJob(ctx context.Context, job *DeleteJob) error {
	if s == nil || s.Dapr == nil || s.Log == nil || job == nil {
		return nil
	}
	job.UpdatedAt = nowStamp()
	_, err := s.Dapr.SetState(ctx, s.Log.StateStore(), deleteJobStateKey(s, job.TargetType, job.TargetID), job, "")
	s.publish(projectsLog, "resource.delete.progress", map[string]any{
		"targetType": job.TargetType,
		"targetId":   job.TargetID,
		"status":     job.Status,
		"jobId":      job.JobID,
	})
	return err
}

func (s *Server) acquirePurgeRun(key string) (func(), bool) {
	s.purgeMu.Lock()
	if s.purgeRunning == nil {
		s.purgeRunning = map[string]bool{}
	}
	if s.purgeRunning[key] {
		s.purgeMu.Unlock()
		return nil, false
	}
	s.purgeRunning[key] = true
	s.purgeMu.Unlock()
	return func() {
		s.purgeMu.Lock()
		delete(s.purgeRunning, key)
		s.purgeMu.Unlock()
	}, true
}

// ---------- 写栅栏（Deletion Fence） ----------

func (s *Server) markProjectDeleting(projID string, on bool) {
	if s == nil || strings.TrimSpace(projID) == "" {
		return
	}
	s.deletingMu.Lock()
	if s.deletingProjects == nil {
		s.deletingProjects = map[string]bool{}
	}
	if on {
		s.deletingProjects[projID] = true
	} else {
		delete(s.deletingProjects, projID)
	}
	s.deletingMu.Unlock()
}

func (s *Server) markUnitDeleting(unitID string, on bool) {
	if s == nil || strings.TrimSpace(unitID) == "" {
		return
	}
	s.deletingMu.Lock()
	if s.deletingUnits == nil {
		s.deletingUnits = map[string]bool{}
	}
	if on {
		s.deletingUnits[unitID] = true
	} else {
		delete(s.deletingUnits, unitID)
	}
	s.deletingMu.Unlock()
}

func (s *Server) isProjectDeletingMem(projID string) bool {
	if s == nil || projID == "" {
		return false
	}
	s.deletingMu.RLock()
	ok := s.deletingProjects[projID]
	s.deletingMu.RUnlock()
	return ok
}

func (s *Server) isUnitDeletingMem(unitID string) bool {
	if s == nil || unitID == "" {
		return false
	}
	s.deletingMu.RLock()
	ok := s.deletingUnits[unitID]
	s.deletingMu.RUnlock()
	return ok
}

func (s *Server) isProjectDeleting(ctx context.Context, projID string) bool {
	projID = strings.TrimSpace(projID)
	if s == nil || projID == "" {
		return false
	}
	if s.isProjectDeletingMem(projID) {
		return true
	}
	if s.Log == nil {
		return false
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return false
	}
	if p, ok := pv.ProjectByID(projID); ok && p.Deleting {
		return true
	}
	return false
}

func (s *Server) isUnitOrProjectDeleting(ctx context.Context, unitID, projID string) bool {
	unitID = strings.TrimSpace(unitID)
	projID = strings.TrimSpace(projID)
	if s == nil {
		return false
	}
	if unitID != "" && s.isUnitDeletingMem(unitID) {
		return true
	}
	if projID != "" && s.isProjectDeletingMem(projID) {
		return true
	}
	if s.Log == nil {
		return false
	}
	if unitID != "" {
		if uv, err := s.loadUnits(ctx); err == nil {
			for _, u := range uv.Units {
				if u.ID == unitID {
					if u.Deleting {
						return true
					}
					if projID == "" {
						projID = u.Proj
					}
					break
				}
			}
		}
	}
	if projID != "" {
		return s.isProjectDeleting(ctx, projID)
	}
	return false
}

// checkDeletionFence 在 BFF wrap 层拦截对处于 Deleting 态项目/单元的全部新业务写入，
// 防止两阶段彻底删除期间边删边写或重建已删 GitLab 仓（返回 409 Conflict）。
func (s *Server) checkDeletionFence(r *http.Request, c *reqCtx) error {
	if s == nil || s.Log == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	p := r.URL.Path
	// 删除状态机自身入口（重试/续跑）及全局无关写入口放行。
	if strings.HasSuffix(p, "/delete") || strings.HasSuffix(p, "/purge") ||
		p == "/api/role" || p == "/api/demo/purge" || strings.HasPrefix(p, "/api/events/") {
		return nil
	}

	isProjRoute := strings.HasPrefix(p, "/api/projects/") && r.PathValue("id") != ""
	isBrdRoute := p == "/api/brd"
	isUnitRoute := strings.HasPrefix(p, "/api/units/") && r.PathValue("id") != ""
	isUnitQueryRoute := isUnitScopedPath(p)
	if !isProjRoute && !isBrdRoute && !isUnitRoute && !isUnitQueryRoute {
		return nil
	}

	// 快速路径：优先查进程内写栅栏。
	if isProjRoute && s.isProjectDeletingMem(r.PathValue("id")) {
		return errDeletingConflict
	}
	if isBrdRoute && s.isProjectDeletingMem(brdProj(r)) {
		return errDeletingConflict
	}
	if isUnitRoute && s.isUnitDeletingMem(r.PathValue("id")) {
		return errDeletingConflict
	}
	if isUnitQueryRoute && s.isUnitDeletingMem(c.PBC) {
		return errDeletingConflict
	}

	// 权威账本检查：仅当账本中确实存在 Deleting 标记的对象时生效，对正常请求零副作用。
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	if isProjRoute {
		if proj, ok := pv.ProjectByID(r.PathValue("id")); ok && proj.Deleting {
			return errDeletingConflict
		}
		if uid := strings.TrimSpace(r.PathValue("unitID")); uid != "" {
			if uv, uerr := s.unitRegistry(r, c); uerr == nil {
				for _, u := range uv.Units {
					if u.ID == uid && u.Deleting {
						return errDeletingConflict
					}
				}
			}
		}
		return nil
	}
	if isBrdRoute {
		if proj, ok := pv.ProjectByID(brdProj(r)); ok && proj.Deleting {
			return errDeletingConflict
		}
		return nil
	}

	unitID := c.PBC
	if isUnitRoute {
		unitID = r.PathValue("id")
	}
	if unitID == "" {
		return nil
	}
	uv, err := s.unitRegistry(r, c)
	if err != nil {
		return err
	}
	for _, u := range uv.Units {
		if u.ID == unitID {
			if u.Deleting {
				return errDeletingConflict
			}
			if proj, ok := pv.ProjectByID(u.Proj); ok && proj.Deleting {
				return errDeletingConflict
			}
			return nil
		}
	}
	return nil
}

// ---------- 托管仓库三重硬保护与权威发现 ----------

// isSafeManagedGitLabRepo 对待删仓库执行服务端三重硬校验（策略 1A）：
//  1. binding.Managed == true && Provider == "gitlab" && CredentialID == ""
//  2. defaultGitLab 已配置且仓库路径严格位于 defaultGitLab.Group + "/" 命名空间下
//  3. 目标必须来自服务端权威账本，绝不信任前端传入路径
func isSafeManagedGitLabRepo(cfg *scm.DefaultGitLab, b *store.UnitRepoBinding) bool {
	if cfg == nil || b == nil {
		return false
	}
	if !b.Managed || !strings.EqualFold(strings.TrimSpace(b.Provider), "gitlab") || strings.TrimSpace(b.CredentialID) != "" {
		return false
	}
	group := strings.Trim(strings.TrimSpace(cfg.Group), "/")
	repo := strings.Trim(strings.TrimSpace(b.Repo), "/")
	if group == "" || repo == "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(repo), strings.ToLower(group)+"/")
}

func (s *Server) collectUnitReposForPurge(ctx context.Context, u store.Unit, probeMissing bool) (managed []DeleteRepoItem, external []DeleteRepoItem) {
	seenManaged := map[string]bool{}
	seenExternal := map[string]bool{}
	addManaged := func(repo, webURL, note string) {
		repo = strings.Trim(strings.TrimSpace(repo), "/")
		if repo == "" || s.defaultGitLab == nil {
			return
		}
		group := strings.Trim(strings.TrimSpace(s.defaultGitLab.Group), "/")
		if group == "" || !strings.HasPrefix(strings.ToLower(repo), strings.ToLower(group)+"/") {
			return
		}
		low := strings.ToLower(repo)
		if seenManaged[low] {
			return
		}
		seenManaged[low] = true
		if webURL == "" {
			webURL = strings.TrimRight(s.defaultGitLab.BaseURL, "/") + "/" + repo
		}
		managed = append(managed, DeleteRepoItem{
			Scope:    "unit",
			UnitID:   u.ID,
			UnitName: u.Name,
			Provider: "gitlab",
			Repo:     repo,
			WebURL:   webURL,
			Managed:  true,
			Note:     note,
		})
	}
	addExternal := func(provider, baseURL, repo, webURL, note string) {
		repo = strings.Trim(strings.TrimSpace(repo), "/")
		if repo == "" {
			return
		}
		low := strings.ToLower(provider + ":" + repo)
		if seenExternal[low] {
			return
		}
		seenExternal[low] = true
		if webURL == "" {
			webURL = repoWebURL(provider, baseURL, repo)
		}
		external = append(external, DeleteRepoItem{
			Scope:    "unit",
			UnitID:   u.ID,
			UnitName: u.Name,
			Provider: provider,
			Repo:     repo,
			WebURL:   webURL,
			Managed:  false,
			Note:     note,
		})
	}

	if u.Repo != nil && strings.TrimSpace(u.Repo.Repo) != "" {
		if isSafeManagedGitLabRepo(s.defaultGitLab, u.Repo) {
			addManaged(u.Repo.Repo, u.Repo.WebURL, "Ginloop 自动托管 GitLab 仓库")
		} else {
			addExternal(u.Repo.Provider, u.Repo.BaseURL, u.Repo.Repo, u.Repo.WebURL, "用户手动绑定外部单元仓（仅解绑，不删远端）")
		}
	}

	// 兜底 1：扫描该单元账本历史 FactRepoCommitted 中 managed==true 的记录（防建仓后解绑或异常落账遗漏）。
	if s.defaultGitLab != nil {
		if facts, err := s.Log.Load(ctx, u.ID); err == nil {
			for _, f := range facts {
				if f.Type != store.FactRepoCommitted {
					continue
				}
				var p struct {
					Provider string `json:"provider"`
					Repo     string `json:"repo"`
					WebURL   string `json:"webUrl"`
					Managed  bool   `json:"managed"`
				}
				if json.Unmarshal(f.Payload, &p) == nil && p.Managed && strings.EqualFold(p.Provider, "gitlab") && p.Repo != "" {
					addManaged(p.Repo, p.WebURL, "历史托管提交记录关联的 GitLab 仓库")
				}
			}
		}
	}

	// 兜底 2：若 unit.Repo==nil 且启用了默认托管 GitLab，只读探查 <group>/<slug> 并核对 description 归属签名。
	if probeMissing && u.Repo == nil && s.defaultGitLab != nil && domain.ParseKind(u.Kind) == domain.KindPBC {
		group := strings.Trim(strings.TrimSpace(s.defaultGitLab.Group), "/")
		candidate := group + "/" + scm.GitLabRepoSlug(u.ID)
		if !seenManaged[strings.ToLower(candidate)] {
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			glProj, ok, err := scm.GetGitLabProject(probeCtx, scmHTTPClient, s.defaultGitLab, candidate)
			cancel()
			if err == nil && ok && strings.Contains(glProj.Description, "Ginloop 交付单元仓库") && strings.Contains(glProj.Description, u.ID) {
				addManaged(glProj.PathWithNamespace, glProj.WebURL, "托管群组探查发现的未落账托管仓")
			}
		}
	}

	return managed, external
}

func isLocalPreviewRelease(b store.ReleaseBatch) bool {
	return b.Remote == nil && (strings.EqualFold(strings.TrimSpace(b.Env), "test") || strings.EqualFold(strings.TrimSpace(b.Env), "dev"))
}

func (s *Server) findActiveRemoteReleases(ctx context.Context, projID, unitID string) ([]DeleteActiveRelease, error) {
	rv, err := s.loadReleases(ctx)
	if err != nil {
		return nil, err
	}
	var out []DeleteActiveRelease
	for _, b := range rv.Batches {
		if b.Proj != projID || b.Status != "active" || isLocalPreviewRelease(b) {
			continue
		}
		var deployedUnits []string
		matchedTarget := false
		for _, u := range b.Units {
			if u.Status != "deployed" {
				continue
			}
			deployedUnits = append(deployedUnits, u.ID)
			if unitID == "" || u.ID == unitID {
				matchedTarget = true
			}
		}
		if !matchedTarget || len(deployedUnits) == 0 {
			continue
		}
		item := DeleteActiveRelease{
			BatchID: b.ID,
			Env:     b.Env,
			Mode:    b.Mode,
			Units:   deployedUnits,
		}
		if b.Remote != nil {
			item.Provider = b.Remote.Provider
			if b.Remote.DeployMode != "" {
				item.Mode = b.Remote.DeployMode
			}
			item.PublicURL = nonEmptyOr(b.Remote.PublicPreviewURL, b.Remote.PublicURL)
		}
		out = append(out, item)
	}
	return out, nil
}

// collectUnitWorkflowIDs 扫描单个交付单元的全部 5 类 Dapr Workflow 实例 ID（分在跑与全部历史以便 Terminate + Purge）。
func (s *Server) collectUnitWorkflowIDs(ctx context.Context, projID, unitID string, projFacts []store.Fact) (active []string, all []string) {
	seenActive := map[string]bool{}
	seenAll := map[string]bool{}
	add := func(id string, isActive bool) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if !seenAll[id] {
			seenAll[id] = true
			all = append(all, id)
		}
		if isActive && !seenActive[id] {
			seenActive[id] = true
			active = append(active, id)
		}
	}

	unitFacts, err := s.Log.Load(ctx, unitID)
	if err == nil && len(unitFacts) > 0 {
		if view, err := store.Project(unitID, unitFacts); err == nil {
			for _, it := range view.Items {
				if it == nil {
					continue
				}
				running := it.Run == "running" || it.Run == "waiting"
				if it.Run != "" && it.Run != "idle" {
					add(s.instanceID(it.ID), running)
				}
				if it.SpecDelivery != nil && it.SpecDelivery.Instance != "" {
					specActive := it.SpecDelivery.Stage != "" && it.SpecDelivery.Stage != "done" && it.SpecDelivery.Stage != "failed" && it.SpecDelivery.Stage != "canceled"
					add(it.SpecDelivery.Instance, specActive)
				}
			}
		}
		if regFacts, rerr := s.sharedLog().Load(ctx, unitsLog); rerr == nil {
			if gens, gerr := store.ProjectBacklogGenerations(projID, unitID, unitsLog, regFacts, unitFacts); gerr == nil {
				for _, g := range gens {
					isAct := g.Status == store.BacklogGenerationQueued
					add(g.ID, isAct)
				}
			}
			if runs, rerr2 := store.ProjectBacklogRuns(projID, unitID, unitsLog, regFacts, unitFacts); rerr2 == nil {
				for _, run := range runs {
					isAct := run.Status == "queued" || run.Status == "running"
					add(run.ID, isAct)
					if run.RuntimeAttemptID != "" {
						add(run.RuntimeAttemptID, isAct)
					}
				}
			}
		}
	}

	if runsView, err := store.ProjectADDesignRuns(projFacts, projID); err == nil {
		scope := "pbc:" + unitID
		for i := range runsView.Runs {
			r := &runsView.Runs[i]
			if r.Run.Scope != scope {
				continue
			}
			isAct := !domain.ADDesignRunTerminal(r.State)
			add(s.instanceID(designCurrentInstance(runsView, r)), isAct)
			add(s.instanceID(r.Run.RunID), isAct)
		}
	}
	return active, all
}

// collectProjectDesignWorkflowIDs 收集项目级宏观/全量/修订架构设计 Workflow 实例 ID。
func (s *Server) collectProjectDesignWorkflowIDs(projID string, projFacts []store.Fact) (active []string, all []string) {
	runsView, err := store.ProjectADDesignRuns(projFacts, projID)
	if err != nil {
		return nil, nil
	}
	seenAll := map[string]bool{}
	seenAct := map[string]bool{}
	add := func(id string, isAct bool) {
		if id == "" {
			return
		}
		if !seenAll[id] {
			seenAll[id] = true
			all = append(all, id)
		}
		if isAct && !seenAct[id] {
			seenAct[id] = true
			active = append(active, id)
		}
	}
	for i := range runsView.Runs {
		r := &runsView.Runs[i]
		isAct := !domain.ADDesignRunTerminal(r.State)
		add(s.instanceID(designCurrentInstance(runsView, r)), isAct)
		add(s.instanceID(r.Run.RunID), isAct)
	}
	return active, all
}

// collectProjectSessions 返回绑定到指定项目的全部 Super Agent 会话及其 goalID。
type projectSessionRef struct {
	SessionID string
	GoalID    string
	Running   bool
}

func (s *Server) collectProjectSessions(ctx context.Context, projID string) []projectSessionRef {
	if s == nil || s.Log == nil {
		return nil
	}
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil || len(facts) == 0 {
		return nil
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return nil
	}
	var out []projectSessionRef
	for _, sid := range ids {
		sFacts, err := s.Log.Load(ctx, store.SessionLedger(sid))
		if err != nil || len(sFacts) == 0 {
			continue
		}
		view, err := store.ProjectSession(sid, sFacts)
		if err != nil || view.Session.Binding == nil || view.Session.Binding.ProjectID != projID {
			continue
		}
		running := view.Active != ""
		if s.agentSessions != nil && s.agentSessions.isRunning(sid) {
			running = true
		}
		out = append(out, projectSessionRef{
			SessionID: sid,
			GoalID:    view.Session.Binding.GoalID,
			Running:   running,
		})
	}
	return out
}

// ---------- 预检计划构造 ----------

func (s *Server) buildUnitDeletePlan(ctx context.Context, unitID string) (*DeletePlan, store.Unit, *store.ProjectRow, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return nil, store.Unit{}, nil, err
	}
	var unit store.Unit
	found := false
	unitNames := map[string]string{}
	for _, u := range uv.Units {
		unitNames[u.ID] = nonEmptyOr(u.Name, u.ID)
		if u.ID == unitID {
			unit = u
			found = true
		}
	}
	if !found {
		return nil, store.Unit{}, nil, fmt.Errorf("%w：单元 %s 不存在", errNotFound, unitID)
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return nil, store.Unit{}, nil, err
	}
	proj, _ := pv.ProjectByID(unit.Proj)
	projName := unit.Proj
	if proj != nil && proj.Name != "" {
		projName = proj.Name
	}

	plan := &DeletePlan{
		TargetType:           "unit",
		TargetID:             unit.ID,
		TargetName:           nonEmptyOr(unit.Name, unit.ID),
		ProjectID:            unit.Proj,
		ProjectName:          projName,
		CreatedSeq:           unit.RegistrySeq,
		Deleting:             unit.Deleting,
		Units:                []DeletePlanUnit{{ID: unit.ID, Name: nonEmptyOr(unit.Name, unit.ID), Kind: unit.Kind}},
		ManagedRepos:         []DeleteRepoItem{},
		ExternalRepos:        []DeleteRepoItem{},
		RunningProcesses:     []DeleteRuntimeItem{},
		DockerContainers:     []pipeline.DockerUnitContainer{},
		ActiveWorkflows:      []string{},
		IncomingDeps:         []DeleteBlueprintDep{},
		OutgoingDeps:         []DeleteBlueprintDep{},
		ActiveRemoteReleases: []DeleteActiveRelease{},
	}

	if proj != nil && proj.Shared {
		plan.Blocked = true
		plan.SharedBlocked = true
		plan.BlockReason = "共享加入的项目仅支持退出或归档，不允许物理销毁其交付单元"
	}
	if proj != nil && proj.AssemblyRepo != nil && strings.TrimSpace(proj.AssemblyRepo.Repo) != "" {
		plan.HasAssemblyRepo = true
		plan.AssemblyRepoNotice = fmt.Sprintf("该项目绑定了外部装配仓 %s，平台不会私自修改外部仓，删除后请按需手动清理装配仓引用。", proj.AssemblyRepo.Repo)
	}

	managed, external := s.collectUnitReposForPurge(ctx, unit, true)
	plan.ManagedRepos = append(plan.ManagedRepos, managed...)
	plan.ExternalRepos = append(plan.ExternalRepos, external...)

	// 运行中本机预览进程 & Docker 容器。
	if s.Pipe != nil {
		if s.Pipe.Dep != nil {
			for _, inst := range s.Pipe.Dep.UnitInstances(unit.ID) {
				plan.RunningProcesses = append(plan.RunningProcesses, DeleteRuntimeItem{
					UnitID: unit.ID, Env: inst.Env, URL: inst.URL, PID: inst.PID,
				})
			}
		}
		if containers, err := s.Pipe.ListUnitDockerContainers(ctx, unit.ID); err == nil && len(containers) > 0 {
			plan.DockerContainers = append(plan.DockerContainers, containers...)
		}
	}

	// 在跑工作流 / DAG / AI 任务。
	projFacts, _ := s.sharedLog().Load(ctx, projectsLog)
	activeWFs, _ := s.collectUnitWorkflowIDs(ctx, unit.Proj, unit.ID, projFacts)
	plan.ActiveWorkflows = append(plan.ActiveWorkflows, activeWFs...)
	if s.storyDAG != nil && s.storyDAG.HasActiveBatch(unit.ID) {
		plan.ActiveWorkflows = append(plan.ActiveWorkflows, "story-dag:"+unit.ID)
	}
	if s.hasRunningUnitAIJobs(unit.Proj, unit.ID) {
		plan.ActiveWorkflows = append(plan.ActiveWorkflows, "ai-job:"+unit.ID)
	}

	// 蓝图依赖边分析（入边高亮警告：其他 PBC 依赖当前 PBC）。
	if bp, err := s.loadBlueprint(ctx, unit.Proj); err == nil && bp != nil {
		for _, e := range bp.Edges {
			if e.To == unit.ID && e.From != unit.ID {
				plan.IncomingDeps = append(plan.IncomingDeps, DeleteBlueprintDep{
					From:     e.From,
					FromName: nonEmptyOr(unitNames[e.From], e.From),
					To:       e.To,
					ToName:   nonEmptyOr(unitNames[e.To], e.To),
					Via:      e.Via,
				})
			} else if e.From == unit.ID {
				plan.OutgoingDeps = append(plan.OutgoingDeps, DeleteBlueprintDep{
					From:     e.From,
					FromName: nonEmptyOr(unitNames[e.From], e.From),
					To:       e.To,
					ToName:   nonEmptyOr(unitNames[e.To], e.To),
					Via:      e.Via,
				})
			}
		}
	}

	// 远端活跃发布批次检查（策略 3A：拦截引导先在发布编排回滚下线）。
	if activeRels, err := s.findActiveRemoteReleases(ctx, unit.Proj, unit.ID); err == nil && len(activeRels) > 0 {
		plan.ActiveRemoteReleases = activeRels
		if !plan.Blocked {
			plan.Blocked = true
			envs := make([]string, 0, len(activeRels))
			for _, ar := range activeRels {
				envs = append(envs, ar.Env)
			}
			plan.BlockReason = fmt.Sprintf("该 PBC 仍在远端环境（%s）存在活跃发布批次，请先在「发布编排」回滚下线后再彻底删除", strings.Join(envs, "、"))
		}
	}

	// 专属 Webhook 计数。
	if hooks, _, err := s.gitWebhooks(ctx); err == nil {
		for _, h := range hooks {
			if !h.Revoked && h.UnitID == unit.ID {
				plan.WebhookCount++
			}
		}
	}

	if job, err := s.loadDeleteJob(ctx, "unit", unit.ID); err == nil && job != nil && job.Status != "completed" {
		plan.ExistingJob = job
	}

	return plan, unit, proj, nil
}

func (s *Server) buildProjectDeletePlan(ctx context.Context, projID string) (*DeletePlan, store.ProjectRow, []store.Unit, error) {
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return nil, store.ProjectRow{}, nil, err
	}
	proj, ok := pv.ProjectByID(projID)
	if !ok {
		return nil, store.ProjectRow{}, nil, fmt.Errorf("%w：项目 %s 不存在", errNotFound, projID)
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return nil, *proj, nil, err
	}
	var childUnits []store.Unit
	for _, u := range uv.Units {
		if u.Proj == projID {
			childUnits = append(childUnits, u)
		}
	}

	plan := &DeletePlan{
		TargetType:           "project",
		TargetID:             proj.ID,
		TargetName:           nonEmptyOr(proj.Name, proj.ID),
		ProjectID:            proj.ID,
		ProjectName:          nonEmptyOr(proj.Name, proj.ID),
		Deleting:             proj.Deleting,
		Units:                make([]DeletePlanUnit, 0, len(childUnits)),
		ManagedRepos:         []DeleteRepoItem{},
		ExternalRepos:        []DeleteRepoItem{},
		RunningProcesses:     []DeleteRuntimeItem{},
		DockerContainers:     []pipeline.DockerUnitContainer{},
		ActiveWorkflows:      []string{},
		IncomingDeps:         []DeleteBlueprintDep{},
		OutgoingDeps:         []DeleteBlueprintDep{},
		ActiveRemoteReleases: []DeleteActiveRelease{},
	}

	if proj.Shared {
		plan.Blocked = true
		plan.SharedBlocked = true
		plan.BlockReason = "共享加入的项目仅支持退出或归档，不允许物理销毁"
	}

	// 项目级外部主仓 / 装配仓：策略 1A，恒定仅解绑，绝不调用远端删库。
	if proj.Repo != nil && strings.TrimSpace(proj.Repo.Repo) != "" {
		plan.ExternalRepos = append(plan.ExternalRepos, DeleteRepoItem{
			Scope:    "project",
			Provider: proj.Repo.Provider,
			Repo:     proj.Repo.Repo,
			WebURL:   repoWebURL(proj.Repo.Provider, "", proj.Repo.Repo),
			Managed:  false,
			Note:     "项目主仓（外部手动绑定，仅解绑、绝不删除远端）",
		})
	}
	if proj.AssemblyRepo != nil && strings.TrimSpace(proj.AssemblyRepo.Repo) != "" {
		plan.HasAssemblyRepo = true
		plan.ExternalRepos = append(plan.ExternalRepos, DeleteRepoItem{
			Scope:    "assembly",
			Provider: proj.AssemblyRepo.Provider,
			Repo:     proj.AssemblyRepo.Repo,
			WebURL:   repoWebURL(proj.AssemblyRepo.Provider, "", proj.AssemblyRepo.Repo),
			Managed:  false,
			Note:     "项目装配仓（外部手动绑定，仅解绑、绝不删除远端）",
		})
	}

	projFacts, _ := s.sharedLog().Load(ctx, projectsLog)
	projActiveWFs, _ := s.collectProjectDesignWorkflowIDs(projID, projFacts)
	plan.ActiveWorkflows = append(plan.ActiveWorkflows, projActiveWFs...)
	if r := s.getBRDReviewRun(projID); r != nil && r.Running {
		plan.ActiveWorkflows = append(plan.ActiveWorkflows, "brd-review:"+projID)
	}

	seenManaged := map[string]bool{}
	unitIDSet := map[string]bool{}
	for _, u := range childUnits {
		unitIDSet[u.ID] = true
		plan.Units = append(plan.Units, DeletePlanUnit{ID: u.ID, Name: nonEmptyOr(u.Name, u.ID), Kind: u.Kind})
		mRepos, eRepos := s.collectUnitReposForPurge(ctx, u, true)
		for _, r := range mRepos {
			k := strings.ToLower(r.Repo)
			if !seenManaged[k] {
				seenManaged[k] = true
				plan.ManagedRepos = append(plan.ManagedRepos, r)
			}
		}
		plan.ExternalRepos = append(plan.ExternalRepos, eRepos...)

		if s.Pipe != nil {
			if s.Pipe.Dep != nil {
				for _, inst := range s.Pipe.Dep.UnitInstances(u.ID) {
					plan.RunningProcesses = append(plan.RunningProcesses, DeleteRuntimeItem{
						UnitID: u.ID, Env: inst.Env, URL: inst.URL, PID: inst.PID,
					})
				}
			}
			if containers, err := s.Pipe.ListUnitDockerContainers(ctx, u.ID); err == nil && len(containers) > 0 {
				plan.DockerContainers = append(plan.DockerContainers, containers...)
			}
		}
		uActiveWFs, _ := s.collectUnitWorkflowIDs(ctx, projID, u.ID, projFacts)
		for _, wfID := range uActiveWFs {
			if !slices.Contains(plan.ActiveWorkflows, wfID) {
				plan.ActiveWorkflows = append(plan.ActiveWorkflows, wfID)
			}
		}
		if s.storyDAG != nil && s.storyDAG.HasActiveBatch(u.ID) {
			plan.ActiveWorkflows = append(plan.ActiveWorkflows, "story-dag:"+u.ID)
		}
		if s.hasRunningUnitAIJobs(projID, u.ID) {
			plan.ActiveWorkflows = append(plan.ActiveWorkflows, "ai-job:"+u.ID)
		}
	}

	// 远端活跃发布批次检查（策略 3A）。
	if activeRels, err := s.findActiveRemoteReleases(ctx, projID, ""); err == nil && len(activeRels) > 0 {
		plan.ActiveRemoteReleases = activeRels
		if !plan.Blocked {
			plan.Blocked = true
			envs := make([]string, 0, len(activeRels))
			for _, ar := range activeRels {
				envs = append(envs, ar.Env)
			}
			plan.BlockReason = fmt.Sprintf("该项目仍在远端环境（%s）存在活跃发布批次，请先在「发布编排」回滚下线后再彻底删除", strings.Join(envs, "、"))
		}
	}

	// Super Agent 会话统计。
	sessions := s.collectProjectSessions(ctx, projID)
	plan.SessionCount = len(sessions)
	for _, sr := range sessions {
		if sr.Running {
			plan.ActiveWorkflows = append(plan.ActiveWorkflows, "session:"+sr.SessionID)
		}
	}

	// Webhook / MCP Token / 门户环境计数。
	if hooks, _, err := s.gitWebhooks(ctx); err == nil {
		for _, h := range hooks {
			if !h.Revoked && (h.ProjectID == projID || unitIDSet[h.UnitID]) {
				plan.WebhookCount++
			}
		}
	}
	if mcpView, err := s.loadMCPTokens(ctx, ""); err == nil {
		for _, tok := range mcpView.List {
			if tok.Revoked {
				continue
			}
			if tok.EffectiveScope() == store.MCPTokenScopeProject && tok.Proj == projID {
				plan.ProjectMCPTokenCount++
			} else if tok.EffectiveScope() == store.MCPTokenScopeAll {
				plan.CrossProjectMCPTokenCount++
			}
		}
	}
	portalEnvs := map[string]bool{}
	for _, env := range ReleaseEnvs {
		portalEnvs[env] = true
	}
	if envFacts, err := s.sharedLog().Load(ctx, releaseConfigLog); err == nil {
		if ev, err := store.ProjectReleaseEnvConfigs(envFacts, projID); err == nil {
			for _, e := range ev.Envs {
				portalEnvs[e.ID] = true
			}
		}
	}
	plan.PortalEnvCount = len(portalEnvs)

	if job, err := s.loadDeleteJob(ctx, "project", projID); err == nil && job != nil && job.Status != "completed" {
		plan.ExistingJob = job
	}

	return plan, *proj, childUnits, nil
}

func (s *Server) hasRunningUnitAIJobs(projID, unitID string) bool {
	s.aiDraftMu.Lock()
	for k, r := range s.aiDraftRuns {
		if r != nil && r.Running && strings.HasPrefix(k, projID+"/"+unitID+"/") {
			s.aiDraftMu.Unlock()
			return true
		}
	}
	s.aiDraftMu.Unlock()
	s.reworkMu.Lock()
	for k, stage := range s.aiReworkStages {
		if stage != "" && strings.HasPrefix(k, unitID+":") {
			s.reworkMu.Unlock()
			return true
		}
	}
	s.reworkMu.Unlock()
	return false
}

// ---------- 权限校验公用入口 ----------

func (s *Server) authorizePurgeProject(ctx context.Context, projID string, c reqCtx) (*store.ProjectsView, error) {
	if err := c.requireSigned(); err != nil {
		return nil, err
	}
	if err := c.require(ActPbc); err != nil {
		return nil, err
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := pv.ProjectByID(projID); !ok {
		return nil, fmt.Errorf("%w：项目 %s 不存在", errNotFound, projID)
	}
	if err := checkProjectAccess(pv, projID, c, true); err != nil {
		return nil, err
	}
	return pv, nil
}

func (s *Server) authorizePurgeUnit(ctx context.Context, unitID string, c reqCtx) (store.Unit, *store.ProjectsView, error) {
	if err := c.requireSigned(); err != nil {
		return store.Unit{}, nil, err
	}
	if err := c.require(ActPbc); err != nil {
		return store.Unit{}, nil, err
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return store.Unit{}, nil, err
	}
	var unit store.Unit
	found := false
	for _, u := range uv.Units {
		if u.ID == unitID {
			unit = u
			found = true
			break
		}
	}
	if !found {
		return store.Unit{}, nil, fmt.Errorf("%w：单元 %s 不存在", errNotFound, unitID)
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return store.Unit{}, nil, err
	}
	if err := checkProjectAccess(pv, unit.Proj, c, true); err != nil {
		return store.Unit{}, nil, err
	}
	return unit, pv, nil
}

// ---------- HTTP Handlers ----------

func (s *Server) projectDeletePlan(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	projID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.authorizePurgeProject(r.Context(), projID, c); err != nil {
		return err
	}
	plan, _, _, err := s.buildProjectDeletePlan(r.Context(), projID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, plan)
	return nil
}

func (s *Server) projectDeleteStatus(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	projID := strings.TrimSpace(r.PathValue("id"))
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActPbc); err != nil {
		return err
	}
	if pv, err := s.loadProjects(r.Context()); err == nil {
		if _, ok := pv.ProjectByID(projID); ok {
			if err := checkProjectAccess(pv, projID, c, true); err != nil {
				return err
			}
		}
	}
	job, err := s.loadDeleteJob(r.Context(), "project", projID)
	if err != nil {
		return err
	}
	if job == nil {
		return fmt.Errorf("%w：项目 %s 暂无彻底删除任务记录", errNotFound, projID)
	}
	writeJSON(w, http.StatusOK, job)
	return nil
}

func (s *Server) unitDeletePlan(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	unitID := strings.TrimSpace(r.PathValue("id"))
	if _, _, err := s.authorizePurgeUnit(r.Context(), unitID, c); err != nil {
		return err
	}
	plan, _, _, err := s.buildUnitDeletePlan(r.Context(), unitID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, plan)
	return nil
}

func (s *Server) unitDeleteStatus(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	unitID := strings.TrimSpace(r.PathValue("id"))
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActPbc); err != nil {
		return err
	}
	if uv, err := s.loadUnits(r.Context()); err == nil {
		for _, u := range uv.Units {
			if u.ID == unitID {
				if pv, perr := s.loadProjects(r.Context()); perr == nil {
					if err := checkProjectAccess(pv, u.Proj, c, true); err != nil {
						return err
					}
				}
				break
			}
		}
	}
	job, err := s.loadDeleteJob(r.Context(), "unit", unitID)
	if err != nil {
		return err
	}
	if job == nil {
		return fmt.Errorf("%w：单元 %s 暂无彻底删除任务记录", errNotFound, unitID)
	}
	writeJSON(w, http.StatusOK, job)
	return nil
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	projID := strings.TrimSpace(r.PathValue("id"))
	pv, err := s.authorizePurgeProject(r.Context(), projID, c)
	if err != nil {
		return err
	}
	var in deleteRequestBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w：请求体格式错误：%v", errBadRequest, err)
	}

	plan, proj, childUnits, err := s.buildProjectDeletePlan(r.Context(), projID)
	if err != nil {
		return err
	}
	if plan.SharedBlocked || proj.Shared {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "共享加入的项目仅支持退出或归档，不允许物理销毁"})
		return nil
	}
	if plan.Blocked {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":                plan.BlockReason,
			"blocked":              true,
			"activeRemoteReleases": plan.ActiveRemoteReleases,
		})
		return nil
	}
	// confirmName 改为可选兼容字段：未传或留空直接放行（含 Deleting 态断点重试），降低批量清理摩擦；
	// 若旧版/外部调用方显式传入非空 confirmName，仍核对与项目名称一致。
	if cn := strings.TrimSpace(in.ConfirmName); cn != "" && cn != strings.TrimSpace(plan.TargetName) {
		return fmt.Errorf("%w：确认名称与项目名称「%s」不匹配", errBadRequest, plan.TargetName)
	}
	if len(plan.ManagedRepos) > 0 && !in.ConfirmDeleteRepos && !in.ForceSkipFailedExternal {
		return fmt.Errorf("%w：存在 %d 个托管 GitLab 仓库，请先勾选确认永久删除仓库", errBadRequest, len(plan.ManagedRepos))
	}

	release, ok := s.acquirePurgeRun("project:" + projID)
	if !ok {
		return fmt.Errorf("%w：该项目正在执行彻底删除，请勿重复发起", errDeletingConflict)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()

	job, err := s.executeProjectDelete(ctx, pv.Seq, proj, childUnits, plan, c.Role.String(), in.ForceSkipFailedExternal)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, job)
	return nil
}

func (s *Server) purgeUnit(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	unitID := strings.TrimSpace(r.PathValue("id"))
	unit, _, err := s.authorizePurgeUnit(r.Context(), unitID, c)
	if err != nil {
		return err
	}
	var in deleteRequestBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w：请求体格式错误：%v", errBadRequest, err)
	}
	if in.CreatedSeq > 0 && unit.RegistrySeq != in.CreatedSeq {
		return fmt.Errorf("%w：交付单元登记版本已变更，请刷新后重试", store.ErrSnapshotChanged)
	}

	plan, unit, proj, err := s.buildUnitDeletePlan(r.Context(), unitID)
	if err != nil {
		return err
	}
	if plan.SharedBlocked || (proj != nil && proj.Shared) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "共享加入的项目仅支持退出或归档，不允许物理销毁其交付单元"})
		return nil
	}
	if plan.Blocked {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":                plan.BlockReason,
			"blocked":              true,
			"activeRemoteReleases": plan.ActiveRemoteReleases,
		})
		return nil
	}
	// confirmName 改为可选兼容字段：未传或留空直接放行（含 Deleting 态断点重试），降低批量清理摩擦；
	// 若旧版/外部调用方显式传入非空 confirmName，仍核对与交付单元名称一致。
	if cn := strings.TrimSpace(in.ConfirmName); cn != "" && cn != strings.TrimSpace(plan.TargetName) {
		return fmt.Errorf("%w：确认名称与交付单元名称「%s」不匹配", errBadRequest, plan.TargetName)
	}
	if len(plan.ManagedRepos) > 0 && !in.ConfirmDeleteRepos && !in.ForceSkipFailedExternal {
		return fmt.Errorf("%w：存在 %d 个托管 GitLab 仓库，请先勾选确认永久删除仓库", errBadRequest, len(plan.ManagedRepos))
	}

	release, ok := s.acquirePurgeRun("unit:" + unitID)
	if !ok {
		return fmt.Errorf("%w：该交付单元正在执行彻底删除，请勿重复发起", errDeletingConflict)
	}
	defer release()

	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()

	job, err := s.executeUnitPurge(ctx, uv.Seq, unit, plan, c.Role.String(), in.ForceSkipFailedExternal)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, job)
	return nil
}

// ---------- 两阶段清理状态机执行引擎 ----------

func (s *Server) initOrResumeDeleteJob(ctx context.Context, targetType, targetID, targetName, projectID, actor string, managedRepos []DeleteRepoItem) *DeleteJob {
	if existing, err := s.loadDeleteJob(ctx, targetType, targetID); err == nil && existing != nil && existing.Status != "completed" {
		existing.Status = "running"
		existing.Error = ""
		existing.Actor = actor
		return existing
	}
	steps := []DeleteStep{
		{ID: "cancel_jobs", Kind: "cancel_jobs", Label: "终止运行中工作流、队列与会话", Status: "pending"},
		{ID: "stop_runtime", Kind: "stop_runtime", Label: "停止本地预览进程、Docker 容器与数据卷", Status: "pending"},
	}
	for i, repo := range managedRepos {
		steps = append(steps, DeleteStep{
			ID:       fmt.Sprintf("delete_repo_%d", i+1),
			Kind:     "delete_repo",
			Label:    fmt.Sprintf("永久删除托管 GitLab 仓库 %s", repo.Repo),
			Resource: repo.Repo,
			Status:   "pending",
		})
	}
	steps = append(steps,
		DeleteStep{ID: "clean_dirs", Kind: "clean_dirs", Label: "清理本地工作目录与 Git Worktree 缓存", Status: "pending"},
		DeleteStep{ID: "finalize_ledger", Kind: "finalize_ledger", Label: "物理擦除专属账本、快照、索引与级联配置", Status: "pending"},
		DeleteStep{ID: "cas_gc", Kind: "cas_gc", Label: "执行 CAS 制品引用垃圾回收", Status: "pending"},
	)
	now := nowStamp()
	return &DeleteJob{
		JobID:      newDeleteJobID(),
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		ProjectID:  projectID,
		Actor:      actor,
		StartedAt:  now,
		UpdatedAt:  now,
		Status:     "running",
		Steps:      steps,
	}
}

func (s *Server) invokeDeleteGitLabRepo(ctx context.Context, fullPath string) (scm.GitLabDeleteResult, error) {
	if s.deleteGitLabProject != nil {
		return s.deleteGitLabProject(ctx, s.defaultGitLab, fullPath)
	}
	return scm.DeleteGitLabProject(ctx, scmHTTPClient, s.defaultGitLab, fullPath)
}

func (s *Server) cancelUnitInMemoryJobs(projID, unitID string) int {
	stopped := 0
	if s.storyDAG != nil && s.storyDAG.CancelUnit(unitID) {
		stopped++
	}
	if s.mergeQueue != nil {
		stopped += s.mergeQueue.CancelUnit(unitID)
	}
	s.reworkMu.Lock()
	for k := range s.aiReworkStages {
		if strings.HasPrefix(k, unitID+":") {
			delete(s.aiReworkStages, k)
			stopped++
		}
	}
	for k := range s.itemAutoRework {
		if strings.HasPrefix(k, unitID+":") {
			delete(s.itemAutoRework, k)
		}
	}
	for k := range s.autoReworkTriggered {
		if strings.HasPrefix(k, unitID+":") {
			delete(s.autoReworkTriggered, k)
		}
	}
	delete(s.unitAutoRework, unitID)
	delete(s.autoReworkChecking, unitID)
	delete(s.autoReworkCheckQueued, unitID)
	s.reworkMu.Unlock()

	s.reviewMu.Lock()
	for k := range s.aiReviewStages {
		if strings.HasPrefix(k, unitID+"/") {
			delete(s.aiReviewStages, k)
			stopped++
		}
	}
	s.reviewMu.Unlock()

	s.checkReviewMu.Lock()
	delete(s.checkReviewStatus, unitID)
	s.checkReviewMu.Unlock()

	s.browserVerifyMu.Lock()
	delete(s.browserVerifyStatus, unitID)
	s.browserVerifyMu.Unlock()

	s.migrationRuns.Delete(unitID)

	s.aiDraftMu.Lock()
	for k := range s.aiDraftRuns {
		if strings.HasPrefix(k, projID+"/"+unitID+"/") {
			delete(s.aiDraftRuns, k)
			stopped++
		}
	}
	s.aiDraftMu.Unlock()
	return stopped
}

func (s *Server) terminateAndPurgeWorkflows(ctx context.Context, activeIDs, allIDs []string) (terminated, purged int) {
	if s.Dapr == nil {
		return 0, 0
	}
	for _, id := range activeIDs {
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := s.Dapr.TerminateWorkflow(wctx, s.Comp, id); err == nil {
			terminated++
		}
		cancel()
	}
	for _, id := range allIDs {
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := s.Dapr.PurgeWorkflow(wctx, s.Comp, id); err == nil {
			purged++
		}
		cancel()
	}
	return terminated, purged
}

func (s *Server) cleanupUnitLocalDirs(unitID string, extraEnvs []string) (int, error) {
	cleaned := 0
	// 1) gitwt bare 仓与 Story worktrees（优先复用 mergeQueue 的同一 Manager 实例以共享互斥锁）。
	var wtMgr *gitwt.Manager
	if s.mergeQueue != nil {
		wtMgr = s.mergeQueue.WorktreeManager()
	}
	if wtMgr == nil {
		wtMgr = gitwt.NewManager(defaultGitWTBaseDir())
	}
	if err := wtMgr.RemoveUnit(unitID); err != nil {
		return cleaned, err
	}
	cleaned++

	// 2) WORK_DIR/<unitID> 与 ARTIFACT_DIR/spec-data/<hash>。
	if s.Pipe != nil {
		n, err := s.Pipe.PurgeUnitDirs(unitID, extraEnvs)
		if err != nil {
			return cleaned, err
		}
		cleaned += n
	}
	return cleaned, nil
}

func (s *Server) cleanupUnitRuntime(ctx context.Context, unitID string, extraEnvs []string) (string, error) {
	if s.Pipe == nil {
		return "无本机运行时实例", nil
	}
	stoppedProcs := s.Pipe.StopUnit(unitID)
	dockerRes, err := s.Pipe.PurgeUnitDockerResources(ctx, unitID, extraEnvs)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("已停止本机进程 %d 个；Docker 清理容器 %d 个、镜像 %d 个、数据卷 %d 个",
		stoppedProcs, len(dockerRes.RemovedContainers), len(dockerRes.RemovedImages), len(dockerRes.RemovedVolumes)), nil
}

func (s *Server) executeUnitPurge(
	ctx context.Context,
	unitsSeq int,
	unit store.Unit,
	plan *DeletePlan,
	actor string,
	forceSkipFailedExternal bool,
) (*DeleteJob, error) {
	job := s.initOrResumeDeleteJob(ctx, "unit", unit.ID, plan.TargetName, unit.Proj, actor, plan.ManagedRepos)
	for _, ext := range plan.ExternalRepos {
		if !slices.Contains(job.UnlinkedRepos, ext.Repo) {
			job.UnlinkedRepos = append(job.UnlinkedRepos, ext.Repo)
		}
	}

	// 阶段一：落 unit.purge.started 写栅栏（CAS 防并发启动）+ 进程内栅栏。
	s.markUnitDeleting(unit.ID, true)
	if !unit.Deleting {
		payload := store.UnitPurgeStartedPayload{
			ID: unit.ID, Proj: unit.Proj, CreatedSeq: unit.RegistrySeq, JobID: job.JobID, By: actor, At: nowStamp(),
		}
		if _, err := s.sharedLog().AppendOp(ctx, unitsLog, "unit/purge/started/"+unit.ID+"/"+fmt.Sprintf("%d", unit.RegistrySeq),
			store.FactUnitPurgeStarted, actor, payload, store.AppendCondition{AfterSeq: unitsSeq}); err != nil {
			s.markUnitDeleting(unit.ID, false)
			return nil, err
		}
		s.publish(unitsLog, store.FactUnitPurgeStarted, map[string]any{"id": unit.ID, "proj": unit.Proj, "jobId": job.JobID})
	}
	_ = s.saveDeleteJob(ctx, job)

	extraEnvs := s.projectEnvNames(ctx, unit.Proj)
	projFacts, _ := s.sharedLog().Load(ctx, projectsLog)

	// 阶段二：步骤 1~4（外部资源先行，本地账本殿后）。
	hasPreFinalizeFailure := false
	firstFailErr := ""
	for i := range job.Steps {
		step := &job.Steps[i]
		if step.Kind == "finalize_ledger" || step.Kind == "cas_gc" {
			continue
		}
		if step.Status == "done" {
			continue
		}
		if step.Status == "skipped" && forceSkipFailedExternal {
			continue
		}
		step.Status = "running"
		step.Attempts++
		step.Error = ""
		_ = s.saveDeleteJob(ctx, job)

		var detail string
		var stepErr error
		switch step.Kind {
		case "cancel_jobs":
			memStopped := s.cancelUnitInMemoryJobs(unit.Proj, unit.ID)
			activeWFs, allWFs := s.collectUnitWorkflowIDs(ctx, unit.Proj, unit.ID, projFacts)
			termN, purgeN := s.terminateAndPurgeWorkflows(ctx, activeWFs, allWFs)
			detail = fmt.Sprintf("已取消内存任务 %d 项，终止工作流 %d 个、清理历史 %d 个", memStopped, termN, purgeN)
		case "stop_runtime":
			detail, stepErr = s.cleanupUnitRuntime(ctx, unit.ID, extraEnvs)
		case "delete_repo":
			// 三重服务端硬校验：再次核对目标仓库属于平台托管群组。
			if s.defaultGitLab == nil || !strings.HasPrefix(strings.ToLower(step.Resource), strings.ToLower(strings.Trim(s.defaultGitLab.Group, "/"))+"/") {
				stepErr = fmt.Errorf("安全拦截：仓库 %s 未通过托管群组校验", step.Resource)
			} else {
				res, err := s.invokeDeleteGitLabRepo(ctx, step.Resource)
				if err != nil {
					stepErr = err
				} else {
					detail = res.Detail
					if !slices.Contains(job.DeletedRepos, step.Resource) {
						job.DeletedRepos = append(job.DeletedRepos, step.Resource)
					}
				}
			}
		case "clean_dirs":
			n, err := s.cleanupUnitLocalDirs(unit.ID, extraEnvs)
			if err != nil {
				stepErr = err
			} else {
				detail = fmt.Sprintf("已清理本地目录与 worktree 项 %d 处", n)
			}
		}

		if stepErr != nil {
			if forceSkipFailedExternal && (step.Kind == "delete_repo" || step.Kind == "stop_runtime") {
				step.Status = "skipped"
				step.Detail = "用户显式跳过失败的外部项：" + stepErr.Error()
				step.Error = ""
			} else {
				step.Status = "failed"
				step.Error = stepErr.Error()
				hasPreFinalizeFailure = true
				if firstFailErr == "" {
					firstFailErr = stepErr.Error()
				}
			}
		} else {
			step.Status = "done"
			step.Detail = detail
		}
		_ = s.saveDeleteJob(ctx, job)
	}

	if hasPreFinalizeFailure {
		job.Status = "failed"
		job.Error = firstFailErr
		_ = s.saveDeleteJob(ctx, job)
		return job, nil
	}

	// 步骤 5：终态收口（仅在步骤 1~4 全部完成或显式跳过失败外部项后执行）。
	for i := range job.Steps {
		step := &job.Steps[i]
		if step.Kind != "finalize_ledger" || step.Status == "done" {
			continue
		}
		step.Status = "running"
		step.Attempts++
		_ = s.saveDeleteJob(ctx, job)

		clearedEdges, purgedKeys, err := s.finalizeUnitLedgerPurge(ctx, unit, job, actor)
		if err != nil {
			step.Status = "failed"
			step.Error = err.Error()
			job.Status = "failed"
			job.Error = err.Error()
			_ = s.saveDeleteJob(ctx, job)
			return job, nil
		}
		job.ClearedEdges = clearedEdges
		job.PurgedUnits = []string{unit.ID}
		step.Status = "done"
		step.Detail = fmt.Sprintf("物理删键 %d 个，自动解除蓝图悬空边 %d 条，已落 unit.purged", purgedKeys, clearedEdges)
		_ = s.saveDeleteJob(ctx, job)
	}

	// 步骤 6：CAS Mark-and-Sweep GC。
	s.runDeleteJobCASGCStep(ctx, job, false)

	s.markUnitDeleting(unit.ID, false)
	s.invalidateWorkerHistoryCache()
	job.Status = "completed"
	job.Error = ""
	_ = s.saveDeleteJob(ctx, job)
	s.publish(unitsLog, store.FactUnitPurged, map[string]any{"id": unit.ID, "proj": unit.Proj, "jobId": job.JobID})
	return job, nil
}

func (s *Server) finalizeUnitLedgerPurge(ctx context.Context, unit store.Unit, job *DeleteJob, actor string) (clearedEdges int, purgedKeys int, err error) {
	// 1) 自动解除跨 PBC 蓝图悬空边（策略 3A）：追加过滤后的新 FactBlueprintEdge 全量快照。
	if bp, berr := s.loadBlueprint(ctx, unit.Proj); berr == nil && bp != nil && len(bp.Edges) > 0 {
		kept := make([]store.BlueprintEdgeFact, 0, len(bp.Edges))
		for _, e := range bp.Edges {
			if e.From == unit.ID || e.To == unit.ID {
				clearedEdges++
				continue
			}
			kept = append(kept, e)
		}
		if clearedEdges > 0 {
			set := store.BlueprintEdgeSet{Proj: unit.Proj, Edges: kept, By: actor, At: nowStamp()}
			if _, err := s.sharedLog().Append(ctx, unitsLog, store.FactBlueprintEdge, actor, set); err != nil {
				return 0, 0, fmt.Errorf("更新蓝图依赖边快照失败：%w", err)
			}
		}
	}

	// 2) 吊销该单元专属 Webhook、删除密文并擦除 webhooks:<hookID> 审计账本。
	if hooks, _, herr := s.gitWebhooks(ctx); herr == nil {
		for _, h := range hooks {
			if h.UnitID != unit.ID {
				continue
			}
			if !h.Revoked {
				_, _ = s.Log.Append(ctx, integrationsLog, store.FactWebhookRevoked, actor, map[string]string{"id": h.ID})
				s.removeWebhookSecret(ctx, h.SecretID)
			}
			if res, perr := s.Log.PurgeLedger(ctx, "webhooks:"+h.ID); perr == nil {
				purgedKeys += res.TotalDeleted
			}
		}
	}

	// 3) 物理擦除单元专属账本、Checkpoint 与全部派生读索引。
	res, err := s.Log.PurgeLedger(ctx, unit.ID)
	if err != nil {
		return clearedEdges, purgedKeys, fmt.Errorf("物理擦除单元账本失败：%w", err)
	}
	purgedKeys += res.TotalDeleted

	// 4) 共享账本落极简无敏 unit.purged 墓碑（units 与 projects：释放 UnitID 与宏观 AD 候选绑定）。
	deletedRepo := ""
	if len(job.DeletedRepos) > 0 {
		deletedRepo = job.DeletedRepos[0]
	}
	unlinkedRepo := ""
	if len(job.UnlinkedRepos) > 0 {
		unlinkedRepo = job.UnlinkedRepos[0]
	}
	payload := store.UnitPurgedPayload{
		ID:           unit.ID,
		Proj:         unit.Proj,
		CreatedSeq:   unit.RegistrySeq,
		JobID:        job.JobID,
		By:           actor,
		At:           nowStamp(),
		DeletedRepo:  deletedRepo,
		UnlinkedRepo: unlinkedRepo,
	}
	if _, err := s.sharedLog().AppendOp(ctx, unitsLog, "unit/purged/"+unit.ID+"/"+fmt.Sprintf("%d", unit.RegistrySeq),
		store.FactUnitPurged, actor, payload); err != nil {
		return clearedEdges, purgedKeys, fmt.Errorf("写入 units 墓碑事实失败：%w", err)
	}
	if _, err := s.sharedLog().AppendOp(ctx, projectsLog, "project/unit-purged/"+unit.ID+"/"+fmt.Sprintf("%d", unit.RegistrySeq),
		store.FactUnitPurged, actor, payload); err != nil {
		slog.Warn("写入 projects 单元解绑墓碑失败（不影响单元清除）", "unit", unit.ID, "err", err)
	}
	return clearedEdges, purgedKeys, nil
}

func (s *Server) executeProjectDelete(
	ctx context.Context,
	projectsSeq int,
	proj store.ProjectRow,
	childUnits []store.Unit,
	plan *DeletePlan,
	actor string,
	forceSkipFailedExternal bool,
) (*DeleteJob, error) {
	job := s.initOrResumeDeleteJob(ctx, "project", proj.ID, plan.TargetName, proj.ID, actor, plan.ManagedRepos)
	for _, ext := range plan.ExternalRepos {
		if !slices.Contains(job.UnlinkedRepos, ext.Repo) {
			job.UnlinkedRepos = append(job.UnlinkedRepos, ext.Repo)
		}
	}

	// 阶段一：落 project.delete.started 与子单元 unit.purge.started 写栅栏。
	s.markProjectDeleting(proj.ID, true)
	for _, u := range childUnits {
		s.markUnitDeleting(u.ID, true)
	}
	if !proj.Deleting {
		payload := store.ProjectDeleteStartedPayload{
			ID: proj.ID, JobID: job.JobID, By: actor, At: nowStamp(),
		}
		if _, err := s.sharedLog().AppendOp(ctx, projectsLog, "project/delete/started/"+proj.ID,
			store.FactProjectDeleteStarted, actor, payload, store.AppendCondition{AfterSeq: projectsSeq}); err != nil {
			s.markProjectDeleting(proj.ID, false)
			for _, u := range childUnits {
				s.markUnitDeleting(u.ID, false)
			}
			return nil, err
		}
		for _, u := range childUnits {
			if !u.Deleting {
				_, _ = s.sharedLog().AppendOp(ctx, unitsLog, "unit/purge/started/"+u.ID+"/"+fmt.Sprintf("%d", u.RegistrySeq),
					store.FactUnitPurgeStarted, actor, store.UnitPurgeStartedPayload{
						ID: u.ID, Proj: proj.ID, CreatedSeq: u.RegistrySeq, JobID: job.JobID, By: actor, At: nowStamp(),
					})
			}
		}
		s.publish(projectsLog, store.FactProjectDeleteStarted, map[string]any{"id": proj.ID, "jobId": job.JobID})
	}
	_ = s.saveDeleteJob(ctx, job)

	extraEnvs := s.projectEnvNames(ctx, proj.ID)
	projFacts, _ := s.sharedLog().Load(ctx, projectsLog)

	// 阶段二：步骤 1~4（外部资源先行，本地账本殿后）。
	hasPreFinalizeFailure := false
	firstFailErr := ""
	for i := range job.Steps {
		step := &job.Steps[i]
		if step.Kind == "finalize_ledger" || step.Kind == "cas_gc" {
			continue
		}
		if step.Status == "done" {
			continue
		}
		if step.Status == "skipped" && forceSkipFailedExternal {
			continue
		}
		step.Status = "running"
		step.Attempts++
		step.Error = ""
		_ = s.saveDeleteJob(ctx, job)

		var detail string
		var stepErr error
		switch step.Kind {
		case "cancel_jobs":
			memStopped := 0
			// 取消项目 BRD 评审与告警定时器。
			s.brdReviewMu.Lock()
			if _, ok := s.brdReviewRuns[proj.ID]; ok {
				delete(s.brdReviewRuns, proj.ID)
				memStopped++
			}
			s.brdReviewMu.Unlock()
			s.clearProjectAlertTimers(ctx, proj.ID)

			// 取消项目级 Super Agent 在途会话。
			sessions := s.collectProjectSessions(ctx, proj.ID)
			sessCanceled := 0
			for _, sr := range sessions {
				if s.agentSessions != nil && s.agentSessions.cancelRun(sr.SessionID) {
					sessCanceled++
				}
			}

			// 终止项目级设计 Workflow 与全部子单元工作流及内存队列。
			activeWFs, allWFs := s.collectProjectDesignWorkflowIDs(proj.ID, projFacts)
			for _, u := range childUnits {
				memStopped += s.cancelUnitInMemoryJobs(proj.ID, u.ID)
				uAct, uAll := s.collectUnitWorkflowIDs(ctx, proj.ID, u.ID, projFacts)
				activeWFs = append(activeWFs, uAct...)
				allWFs = append(allWFs, uAll...)
			}
			termN, purgeN := s.terminateAndPurgeWorkflows(ctx, activeWFs, allWFs)
			detail = fmt.Sprintf("已取消内存任务 %d 项、中止会话 %d 个，终止工作流 %d 个、清理历史 %d 个",
				memStopped, sessCanceled, termN, purgeN)

		case "stop_runtime":
			totalProcs := 0
			totalContainers := 0
			totalVols := 0
			for _, u := range childUnits {
				if s.Pipe != nil {
					totalProcs += s.Pipe.StopUnit(u.ID)
					dres, err := s.Pipe.PurgeUnitDockerResources(ctx, u.ID, extraEnvs)
					if err != nil {
						stepErr = err
						break
					}
					totalContainers += len(dres.RemovedContainers)
					totalVols += len(dres.RemovedVolumes)
				}
			}
			if stepErr == nil {
				composeDown := s.teardownProjectComposeStacks(ctx, proj.ID)
				detail = fmt.Sprintf("已停止进程 %d 个；清理 Docker 容器 %d 个、数据卷 %d 个、联合编排栈 %d 个",
					totalProcs, totalContainers, totalVols, composeDown)
			}

		case "delete_repo":
			if s.defaultGitLab == nil || !strings.HasPrefix(strings.ToLower(step.Resource), strings.ToLower(strings.Trim(s.defaultGitLab.Group, "/"))+"/") {
				stepErr = fmt.Errorf("安全拦截：仓库 %s 未通过托管群组校验", step.Resource)
			} else {
				res, err := s.invokeDeleteGitLabRepo(ctx, step.Resource)
				if err != nil {
					stepErr = err
				} else {
					detail = res.Detail
					if !slices.Contains(job.DeletedRepos, step.Resource) {
						job.DeletedRepos = append(job.DeletedRepos, step.Resource)
					}
				}
			}

		case "clean_dirs":
			totalCleaned := 0
			for _, u := range childUnits {
				n, err := s.cleanupUnitLocalDirs(u.ID, extraEnvs)
				if err != nil {
					stepErr = err
					break
				}
				totalCleaned += n
			}
			if stepErr == nil {
				detail = fmt.Sprintf("已清理 %d 个单元的本地构建目录、spec-data 与 gitwt 缓存（共 %d 项）", len(childUnits), totalCleaned)
			}
		}

		if stepErr != nil {
			if forceSkipFailedExternal && (step.Kind == "delete_repo" || step.Kind == "stop_runtime") {
				step.Status = "skipped"
				step.Detail = "用户显式跳过失败的外部项：" + stepErr.Error()
				step.Error = ""
			} else {
				step.Status = "failed"
				step.Error = stepErr.Error()
				hasPreFinalizeFailure = true
				if firstFailErr == "" {
					firstFailErr = stepErr.Error()
				}
			}
		} else {
			step.Status = "done"
			step.Detail = detail
		}
		_ = s.saveDeleteJob(ctx, job)
	}

	if hasPreFinalizeFailure {
		job.Status = "failed"
		job.Error = firstFailErr
		_ = s.saveDeleteJob(ctx, job)
		return job, nil
	}

	// 步骤 5：终态收口（全部子单元账本 + 门户 + Webhook + 项目 MCP 令牌 + 专属密文 + 会话 + 共享账本墓碑）。
	for i := range job.Steps {
		step := &job.Steps[i]
		if step.Kind != "finalize_ledger" || step.Status == "done" {
			continue
		}
		step.Status = "running"
		step.Attempts++
		_ = s.saveDeleteJob(ctx, job)

		summary, err := s.finalizeProjectLedgerPurge(ctx, proj, childUnits, job, actor)
		if err != nil {
			step.Status = "failed"
			step.Error = err.Error()
			job.Status = "failed"
			job.Error = err.Error()
			_ = s.saveDeleteJob(ctx, job)
			return job, nil
		}
		step.Status = "done"
		step.Detail = summary
		_ = s.saveDeleteJob(ctx, job)
	}

	// 步骤 6：全局 ARTIFACT_DIR 与私有会话转录仓 Mark-and-Sweep GC。
	s.runDeleteJobCASGCStep(ctx, job, true)

	s.markProjectDeleting(proj.ID, false)
	for _, u := range childUnits {
		s.markUnitDeleting(u.ID, false)
	}
	s.invalidateWorkerHistoryCache()
	job.Status = "completed"
	job.Error = ""
	_ = s.saveDeleteJob(ctx, job)
	s.publish(projectsLog, store.FactProjectDeleted, map[string]any{"id": proj.ID, "jobId": job.JobID})
	return job, nil
}

func (s *Server) finalizeProjectLedgerPurge(ctx context.Context, proj store.ProjectRow, childUnits []store.Unit, job *DeleteJob, actor string) (string, error) {
	purgedKeys := 0
	unitIDs := make([]string, 0, len(childUnits))
	unitSet := map[string]bool{}
	for _, u := range childUnits {
		unitIDs = append(unitIDs, u.ID)
		unitSet[u.ID] = true
		res, err := s.Log.PurgeLedger(ctx, u.ID)
		if err != nil {
			return "", fmt.Errorf("物理擦除子单元 %s 账本失败：%w", u.ID, err)
		}
		purgedKeys += res.TotalDeleted
		_, err = s.sharedLog().AppendOp(ctx, unitsLog, "unit/purged/"+u.ID+"/"+fmt.Sprintf("%d", u.RegistrySeq),
			store.FactUnitPurged, actor, store.UnitPurgedPayload{
				ID: u.ID, Proj: proj.ID, CreatedSeq: u.RegistrySeq, JobID: job.JobID, By: actor, At: nowStamp(),
			})
		if err != nil {
			return "", fmt.Errorf("写入子单元 %s 墓碑事实失败：%w", u.ID, err)
		}
	}
	job.PurgedUnits = unitIDs

	// 1) 门户配置账本：动态环境 + 静态默认环境。
	portalEnvIDs := map[string]bool{}
	for _, env := range ReleaseEnvs {
		portalEnvIDs[env] = true
	}
	var releaseEnvCredIDs []string
	if envFacts, err := s.sharedLog().Load(ctx, releaseConfigLog); err == nil && len(envFacts) > 0 {
		if ev, err := store.ProjectReleaseEnvConfigs(envFacts, proj.ID); err == nil {
			for _, e := range ev.Envs {
				portalEnvIDs[e.ID] = true
				if strings.TrimSpace(e.CredentialID) != "" {
					releaseEnvCredIDs = append(releaseEnvCredIDs, e.CredentialID)
				}
			}
		}
	}
	for envID := range portalEnvIDs {
		if res, err := s.Log.PurgeLedger(ctx, portalLedger(portalEnvironment(proj.ID, envID))); err == nil {
			purgedKeys += res.TotalDeleted
		}
	}

	// 2) Webhook 吊销、删密文与审计账本擦除。
	revokedWebhooks := 0
	if hooks, _, err := s.gitWebhooks(ctx); err == nil {
		for _, h := range hooks {
			if h.ProjectID != proj.ID && !unitSet[h.UnitID] {
				continue
			}
			if !h.Revoked {
				_, _ = s.Log.Append(ctx, integrationsLog, store.FactWebhookRevoked, actor, map[string]string{"id": h.ID})
				s.removeWebhookSecret(ctx, h.SecretID)
				revokedWebhooks++
			}
			if res, perr := s.Log.PurgeLedger(ctx, "webhooks:"+h.ID); perr == nil {
				purgedKeys += res.TotalDeleted
			}
		}
	}
	if res, err := s.Log.PurgeLedger(ctx, "webhooks:project:"+proj.ID); err == nil {
		purgedKeys += res.TotalDeleted
	}

	// 3) MCP 令牌：仅吊销单项目归属令牌（Scope=="project" && Proj==proj.ID），绝不动跨项目令牌（Scope=="all"）。
	revokedMCP := 0
	if mcpView, err := s.loadMCPTokens(ctx, ""); err == nil {
		client, stateStore := s.Log.Client(), s.Log.StateStore()
		for _, tok := range mcpView.List {
			if tok.Revoked || tok.EffectiveScope() != store.MCPTokenScopeProject || tok.Proj != proj.ID {
				continue
			}
			payload := struct {
				ID        string `json:"id"`
				Proj      string `json:"proj,omitempty"`
				Label     string `json:"label,omitempty"`
				Mask      string `json:"mask,omitempty"`
				RevokedBy string `json:"revokedBy"`
				RevokedAt string `json:"revokedAt"`
			}{
				ID: tok.ID, Proj: tok.Proj, Label: tok.Label, Mask: tok.Mask,
				RevokedBy: actor, RevokedAt: nowStamp(),
			}
			if _, err := s.Log.Append(ctx, integrationsLog, store.FactMCPTokenRevoked, actor, payload); err == nil {
				revokedMCP++
				if rawPointer, _, perr := client.GetState(ctx, stateStore, s.mcpPointerKey(tok.ID)); perr == nil && len(rawPointer) > 0 {
					var pointer mcpPointerRecord
					if json.Unmarshal(rawPointer, &pointer) == nil && pointer.Digest != "" {
						_ = client.DeleteState(ctx, stateStore, s.Log.Ledger(mcpTokenDigestKeyPrefix+strings.ToLower(pointer.Digest)))
					}
				}
				_ = client.DeleteState(ctx, stateStore, s.mcpPointerKey(tok.ID))
				_ = client.DeleteState(ctx, stateStore, s.mcpPrefKey(tok.ID))
			}
		}
	}

	// 4) 删除该项目专属的发布环境与可观测加密凭据（绝不动跨项目共享 Git 凭据）。
	exclusiveCredIDs := map[string]bool{}
	for _, cid := range releaseEnvCredIDs {
		exclusiveCredIDs[cid] = true
	}
	if obsFacts, err := s.sharedLog().Load(ctx, store.ObservabilityLog); err == nil && len(obsFacts) > 0 {
		obsByProj := store.ProjectObservability(obsFacts)
		for _, prof := range obsByProj[proj.ID] {
			for _, cid := range []string{prof.Prometheus.CredentialID, prof.Grafana.CredentialID, prof.Loki.CredentialID, prof.Middleware.PostgresCredentialID} {
				if cid = strings.TrimSpace(cid); cid != "" {
					exclusiveCredIDs[cid] = true
				}
			}
		}
		alertsByProj := store.ProjectAlerts(obsFacts)
		if av := alertsByProj[proj.ID]; av != nil {
			for _, ch := range av.Channels {
				if cid := strings.TrimSpace(ch.CredentialID); cid != "" {
					exclusiveCredIDs[cid] = true
				}
			}
		}
	}
	for cid := range exclusiveCredIDs {
		_ = s.Dapr.DeleteState(ctx, s.Log.StateStore(), "gitcred-"+cid)
	}

	// 5) 物理擦除项目关联的全部 Super Agent 会话账本与派发账本，并在试点索引记入 session.purged。
	sessions := s.collectProjectSessions(ctx, proj.ID)
	purgedSessions := 0
	for _, sr := range sessions {
		if sr.GoalID != "" {
			if res, err := s.Log.PurgeLedger(ctx, store.DispatchLedger(sr.GoalID)); err == nil {
				purgedKeys += res.TotalDeleted
			}
		}
		if res, err := s.Log.PurgeLedger(ctx, store.SessionLedger(sr.SessionID)); err == nil {
			purgedKeys += res.TotalDeleted
		}
		if _, err := s.Log.AppendOp(ctx, store.SessionPilotIndex, "session/purged/"+sr.SessionID,
			store.FactSessionPurged, actor, store.SessionPurged{
				SessionID: sr.SessionID, ProjectID: proj.ID, By: actor, At: nowStamp(),
			}); err == nil {
			purgedSessions++
		}
	}

	// 6) 共享全局账本追加极简无敏 project.deleted 墓碑（绝不重写既有 Seq）。
	deletedPayload := store.ProjectDeletedPayload{
		ID:            proj.ID,
		JobID:         job.JobID,
		By:            actor,
		At:            nowStamp(),
		PurgedUnits:   unitIDs,
		DeletedRepos:  job.DeletedRepos,
		UnlinkedRepos: job.UnlinkedRepos,
	}
	// 其余共享账本（units/releases/release-environments/observability/gateway）仅当账本已存在事实时追加墓碑。
	for _, ledger := range []string{unitsLog, releasesLog, releaseConfigLog, store.ObservabilityLog, gatewayLog} {
		existing, err := s.sharedLog().Load(ctx, ledger)
		if err == nil && len(existing) > 0 {
			_, _ = s.sharedLog().AppendOp(ctx, ledger, "project/deleted/"+proj.ID,
				store.FactProjectDeleted, actor, deletedPayload)
		}
	}
	if _, err := s.sharedLog().AppendOp(ctx, projectsLog, "project/deleted/"+proj.ID,
		store.FactProjectDeleted, actor, deletedPayload); err != nil {
		return "", fmt.Errorf("写入 projects 终态墓碑失败：%w", err)
	}

	return fmt.Sprintf("已擦除 %d 个单元（共删键 %d 个）、会话 %d 个、Webhook %d 个、项目级 MCP 令牌 %d 个并落终态墓碑",
		len(childUnits), purgedKeys, purgedSessions, revokedWebhooks, revokedMCP), nil
}

func (s *Server) runDeleteJobCASGCStep(ctx context.Context, job *DeleteJob, includeSessions bool) {
	for i := range job.Steps {
		step := &job.Steps[i]
		if step.Kind != "cas_gc" || step.Status == "done" {
			continue
		}
		step.Status = "running"
		step.Attempts++
		_ = s.saveDeleteJob(ctx, job)

		var parts []string
		if s.Pipe != nil && s.Pipe.Store != nil {
			uv, err := s.loadUnits(ctx)
			if err == nil {
				unitIDs := make([]string, 0, len(uv.Units))
				for _, u := range uv.Units {
					unitIDs = append(unitIDs, u.ID)
				}
				live, err := s.Log.CollectLiveArtifactDigests(ctx, unitIDs, nil)
				if err != nil {
					parts = append(parts, "全局制品扫描跳过："+err.Error())
				} else if sweep, serr := s.Pipe.Store.SweepUnreferenced(live, s.casGCGrace, time.Now()); serr != nil {
					parts = append(parts, "全局制品回收异常："+serr.Error())
				} else {
					parts = append(parts, fmt.Sprintf("全局制品回收 %d 个（保留 %d，宽限跳过 %d）", sweep.Deleted, sweep.Kept, sweep.GraceSkipped))
				}
			}
		}
		if includeSessions && s.agentSessions != nil && s.agentSessions.transcripts != nil {
			if facts, err := s.Log.Load(ctx, store.SessionPilotIndex); err == nil {
				if aliveIDs, err := indexedAgentSessionIDs(facts); err == nil {
					if liveSess, err := s.Log.CollectLiveSessionDigests(ctx, aliveIDs); err == nil {
						if sweep, serr := s.agentSessions.transcripts.SweepUnreferenced(liveSess, s.casGCGrace, time.Now()); serr == nil {
							parts = append(parts, fmt.Sprintf("会话转录回收 %d 个（保留 %d）", sweep.Deleted, sweep.Kept))
						}
					}
				}
			}
		}
		if len(parts) == 0 {
			parts = append(parts, "未启用本地制品目录，无需回收")
		}
		step.Status = "done"
		step.Detail = strings.Join(parts, "；")
		_ = s.saveDeleteJob(ctx, job)
	}
}

func (s *Server) projectEnvNames(ctx context.Context, projID string) []string {
	var out []string
	if envFacts, err := s.sharedLog().Load(ctx, releaseConfigLog); err == nil && len(envFacts) > 0 {
		if ev, err := store.ProjectReleaseEnvConfigs(envFacts, projID); err == nil {
			for _, e := range ev.Envs {
				if e.ID != "" {
					out = append(out, e.ID)
				}
				if e.Name != "" {
					out = append(out, e.Name)
				}
			}
		}
	}
	return out
}

func (s *Server) clearProjectAlertTimers(ctx context.Context, projID string) {
	obsFacts, err := s.sharedLog().Load(ctx, store.ObservabilityLog)
	if err != nil || len(obsFacts) == 0 {
		return
	}
	alerts := store.ProjectAlerts(obsFacts)
	av := alerts[projID]
	if av == nil {
		return
	}
	s.alertEngineMu.Lock()
	for _, rev := range av.Revision {
		delete(s.alertTimers, rev)
	}
	s.alertEngineMu.Unlock()
}

func (s *Server) teardownProjectComposeStacks(ctx context.Context, projID string) int {
	rv, err := s.loadReleases(ctx)
	if err != nil {
		return 0
	}
	seen := map[string]bool{}
	count := 0
	for _, b := range rv.Batches {
		if b.Proj != projID || b.Remote == nil || b.Remote.DeployMode != "compose" || b.Remote.ComposeProject == "" {
			continue
		}
		if seen[b.Remote.ComposeProject] {
			continue
		}
		seen[b.Remote.ComposeProject] = true
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		if err := exec.CommandContext(cctx, "docker", "compose", "-p", b.Remote.ComposeProject, "down", "--remove-orphans").Run(); err == nil {
			count++
		}
		cancel()
	}
	return count
}
