package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 运营入口（Gitee #IL2RJ6）：
//
// 本文件把运营所需的四块能力收口在一处：
//  1. 权限矩阵与生产发布单独授权（从 ops 账本重放，角色 → Act 可配置，生产发布高风险动作必须单独授权）；
//  2. 项目级发布概况（各环境在跑版本、最近批次、失败/回滚记录、PPC 单元「已上线 / 待发布 / 有依赖未上线 / 判不了」视图）；
//  3. 配置与权限变更审计（聚合 ops / integrations / projects / agents 账本的真实配置事实，不含任何凭据明文）；
//  4. ITSM 预留位元数据（显式声明「未实现」，不提供半截按钮）。

const (
	opsMaxReasonRunes = 200
	opsMaxNoteRunes   = 120
	opsMaxNameRunes   = 40
	opsMaxRecentBatch = 20
	opsMaxAuditItems  = 120
)

var opsMemberIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,31}$`)

// opsProdReleaseDecision 是服务端对「当前会话能否执行生产发布」的权威结论。
type opsProdReleaseDecision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
	GrantBy string `json:"grantBy,omitempty"`
	GrantAt string `json:"grantAt,omitempty"`
	Scope   string `json:"scope,omitempty"` // "global" | "project"
	Target  string `json:"target,omitempty"`
}

// opsRolePolicyView 是权限矩阵里每个角色的当前状态。
type opsRolePolicyView struct {
	Role               Role   `json:"role"`
	Name               string `json:"name"`
	Acts               []Act  `json:"acts"`
	Custom             bool   `json:"custom"`
	ProdReleaseAllowed bool   `json:"prodReleaseAllowed"`
	ProdReleaseScope   string `json:"prodReleaseScope,omitempty"`
}

// opsPermissionsView 是权限管理与成员角色的统一投影。
type opsPermissionsView struct {
	Seq                  int                    `json:"seq"`
	CanManagePermissions bool                   `json:"canManagePermissions"`
	ManageBlockedReason  string                 `json:"manageBlockedReason,omitempty"`
	CurrentRole          Role                   `json:"currentRole"`
	CurrentSigned        bool                   `json:"currentSigned"`
	ProdReleaseAuth      opsProdReleaseDecision `json:"prodReleaseAuth"`
	Roles                []opsRolePolicyView    `json:"roles"`
	ActCatalog           []ActMeta              `json:"actCatalog"`
	ProdGrants           []store.OpsProdGrant   `json:"prodGrants"`
	Members              []store.OpsMember      `json:"members"`
	History              []store.OpsAuditEntry  `json:"history"`
}

type opsBatchSummary struct {
	ID            string            `json:"id"`
	Env           string            `json:"env"`
	Mode          string            `json:"mode"`
	Status        string            `json:"status"`
	CurrentForEnv bool              `json:"currentForEnv"`
	SupersededBy  string            `json:"supersededBy,omitempty"`
	By            string            `json:"by"`
	At            string            `json:"at"`
	Reason        string            `json:"reason,omitempty"`
	RollbackBy    string            `json:"rollbackBy,omitempty"`
	RollbackAt    string            `json:"rollbackAt,omitempty"`
	SourceBatch   string            `json:"sourceBatch,omitempty"`
	Units         []opsBatchUnitRef `json:"units"`
}

type opsBatchUnitRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
	Status string `json:"status"`
}

type opsReleaseSummary struct {
	EnvTotal        int `json:"envTotal"`
	EnvOnline       int `json:"envOnline"`
	EnvDead         int `json:"envDead"`
	EnvUnknown      int `json:"envUnknown"`
	BatchTotal      int `json:"batchTotal"`
	FailedCount     int `json:"failedCount"`
	RolledbackCount int `json:"rolledbackCount"`
}

type opsReleaseOverview struct {
	Envs          []releaseEnvRow         `json:"envs"`
	Diff          []domain.ReleaseEnvDiff `json:"diff"`
	RecentBatches []opsBatchSummary       `json:"recentBatches"`
	Incidents     []opsBatchSummary       `json:"incidents"`
	Summary       opsReleaseSummary       `json:"summary"`
}

type opsDepRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// opsPPCUnitView 是运营页里单个 PPC 单元的发布概况。
//
// ReleaseState 只取四态：
//   - online：有真实上线证据（当前生效批次或非撤销部署事实）；
//   - blocked_dep：尚未上线，且蓝图依赖的至少一个单元尚未上线；
//   - pending：尚未上线且无未满足蓝图依赖（是否已打 tag 写在 Detail 与 ReadyToRelease）；
//   - unknown：缺证据或已归档，显式显示「判不了」，绝不判绿。
type opsPPCUnitView struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	Kind             string      `json:"kind"`
	Head             string      `json:"head,omitempty"`
	Tag              string      `json:"tag,omitempty"`
	ReleaseState     string      `json:"releaseState"`
	ReleaseStateText string      `json:"releaseStateText"`
	Detail           string      `json:"detail,omitempty"`
	OnlineEnvs       []string    `json:"onlineEnvs"`
	RuntimeHealth    string      `json:"runtimeHealth"` // ok | dead | unknown
	RuntimeReason    string      `json:"runtimeReason,omitempty"`
	DepKnown         bool        `json:"depKnown"`
	DepReason        string      `json:"depReason,omitempty"`
	UnmetDeps        []opsDepRef `json:"unmetDeps"`
	ReadyToRelease   bool        `json:"readyToRelease"`
}

type opsPPCSummary struct {
	Total      int `json:"total"`
	Online     int `json:"online"`
	Pending    int `json:"pending"`
	BlockedDep int `json:"blockedDep"`
	Unknown    int `json:"unknown"`
}

type opsAuditRecord struct {
	ID       string `json:"id"`
	Ledger   string `json:"ledger"`
	Seq      int    `json:"seq"`
	At       string `json:"at"`
	Actor    string `json:"actor"`
	Category string `json:"category"` // permission | prod_release | member | integration | project_config | worker_config
	Type     string `json:"type"`
	Target   string `json:"target"`
	Summary  string `json:"summary"`
	Reason   string `json:"reason,omitempty"`
	Proj     string `json:"proj,omitempty"`
}

type opsITSMModule struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

type opsITSMPlaceholder struct {
	Implemented     bool            `json:"implemented"`
	StatusText      string          `json:"statusText"`
	Title           string          `json:"title"`
	Note            string          `json:"note"`
	ReservedModules []opsITSMModule `json:"reservedModules"`
}

type projectOpsView struct {
	ObservabilitySummary *opsObservabilitySummary `json:"observabilitySummary,omitempty"`

	Proj            string                 `json:"proj"`
	ProjectName     string                 `json:"projectName"`
	ProjectArchived bool                   `json:"projectArchived"`
	ReleaseOverview opsReleaseOverview     `json:"releaseOverview"`
	PPCUnits        []opsPPCUnitView       `json:"ppcUnits"`
	PPCSummary      opsPPCSummary          `json:"ppcSummary"`
	Permissions     opsPermissionsView     `json:"permissions"`
	ConfigAudits    []opsAuditRecord       `json:"configAudits"`
	ITSM            opsITSMPlaceholder     `json:"itsm"`
	ProdReleaseAuth opsProdReleaseDecision `json:"prodReleaseAuth"`
}

// ---------- 权限读取与判定 ----------

func (s *Server) loadOpsAuth(ctx context.Context) (*store.OpsAuthView, error) {
	if s.Log == nil {
		return store.ProjectOpsAuth(nil, defaultRoleActsMap())
	}
	facts, err := s.Log.Load(ctx, store.OpsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectOpsAuth(facts, defaultRoleActsMap())
}

// effectiveActsForRole 从 ops 账本重放某角色当前生效的标准动作列表。
// 生产发布（ActProdRelease）永远不放进此表，由 evalProdReleaseAuth / requireProdRelease 单独判定。
func (s *Server) effectiveActsForRole(ctx context.Context, role Role) ([]Act, error) {
	if !role.Valid() {
		return slices.Clone(guestActs), nil
	}
	view, err := s.loadOpsAuth(ctx)
	if err != nil {
		return nil, err
	}
	return stringsToActs(view.RoleActs[string(role)]), nil
}

// opsAdminRole 校验「管理权限矩阵 / 授予或撤销生产发布授权 / 管理成员角色」的写权限。
// 与连接器、MCP 令牌保持同一口径：必须签名会话 + ActConfig + SA 角色。
func opsAdminRole(c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return fmt.Errorf("%w：工作台会话未签发，不能修改权限或成员配置", ErrForbidden)
	}
	if err := c.require(ActConfig); err != nil {
		return fmt.Errorf("%w：当前角色 %s 缺少配置权限（ActConfig），不能修改权限或成员配置", ErrForbidden, c.Role)
	}
	if c.Role != RoleSA {
		return fmt.Errorf("%w：权限矩阵、生产发布授权与成员管理只对 SA 开放（当前角色 %s）", ErrForbidden, c.Role)
	}
	return nil
}

func canManageOpsPermissions(c reqCtx) (bool, string) {
	if err := opsAdminRole(c); err != nil {
		return false, strings.TrimPrefix(err.Error(), ErrForbidden.Error()+"：")
	}
	return true, ""
}

// evalProdReleaseAuth 判定当前会话在指定项目下是否拥有生产发布单独授权。
func (s *Server) evalProdReleaseAuth(ctx context.Context, c reqCtx, proj string) (opsProdReleaseDecision, error) {
	if !c.Signed {
		return opsProdReleaseDecision{
			Allowed: false,
			Reason:  "工作台会话未签发，未获得生产发布单独授权",
		}, nil
	}
	if !c.can(ActTag) {
		return opsProdReleaseDecision{
			Allowed: false,
			Reason:  fmt.Sprintf("当前角色 %s 缺少打标与发布权限（ActTag），不能执行生产发布", c.Role),
		}, nil
	}
	view, err := s.loadOpsAuth(ctx)
	if err != nil {
		return opsProdReleaseDecision{}, err
	}
	allowed, grant := view.HasProdRelease(string(c.Role), proj)
	if !allowed || grant == nil {
		return opsProdReleaseDecision{
			Allowed: false,
			Reason:  fmt.Sprintf("生产发布需要单独授权：当前角色 %s 未获得本项目生产发布授权，请先由 SA 在「运营」页授予生产发布权限", c.Role),
		}, nil
	}
	scope := "global"
	if grant.Proj != "" {
		scope = "project"
	}
	target := "角色 " + grant.TargetID
	if grant.TargetType == "member" {
		if grant.TargetName != "" {
			target = fmt.Sprintf("成员 %s（%s）", grant.TargetName, grant.Role)
		} else {
			target = fmt.Sprintf("成员 %s（%s）", grant.TargetID, grant.Role)
		}
	}
	return opsProdReleaseDecision{
		Allowed: true,
		GrantBy: grant.GrantedBy,
		GrantAt: grant.GrantedAt,
		Scope:   scope,
		Target:  target,
	}, nil
}

// requireProdRelease 强制执行高风险「生产发布」单独授权门禁。
// 未授权时返回包装了 ErrForbidden 的错误（HTTP 403），调用方在任何写入与部署动作之前调用。
func (s *Server) requireProdRelease(ctx context.Context, c reqCtx, proj string) error {
	dec, err := s.evalProdReleaseAuth(ctx, c, proj)
	if err != nil {
		return err
	}
	if !dec.Allowed {
		return fmt.Errorf("%w：%s", ErrForbidden, dec.Reason)
	}
	return nil
}

func buildOpsPermissionsView(c reqCtx, pv *store.ProjectsView, auth *store.OpsAuthView, proj string, prodDecision opsProdReleaseDecision) opsPermissionsView {
	canManage, manageReason := canManageOpsPermissions(c)
	roles := make([]opsRolePolicyView, 0, len(allRoles))
	for _, r := range allRoles {
		allowed, grant := auth.HasProdRelease(string(r), proj)
		scope := ""
		if allowed && grant != nil {
			if grant.Proj == "" {
				scope = "全工作空间"
			} else {
				scope = "项目 " + grant.Proj
			}
		}
		roles = append(roles, opsRolePolicyView{
			Role:               r,
			Name:               roleNames[r],
			Acts:               stringsToActs(auth.RoleActs[string(r)]),
			Custom:             auth.RoleCustom[string(r)],
			ProdReleaseAllowed: allowed,
			ProdReleaseScope:   scope,
		})
	}
	// 私有项目边界（#IL2RJE × #IL2RJ6）：对非成员隐藏归属私有项目的项目级授权与变更明细，防止跨空间泄漏私有项目元数据。
	visibleGrants := make([]store.OpsProdGrant, 0, len(auth.ProdGrants))
	for _, g := range auth.ProdGrants {
		if g.Proj != "" && checkProjectAccess(pv, g.Proj, c, false) != nil {
			continue
		}
		visibleGrants = append(visibleGrants, g)
	}
	visibleHistory := make([]store.OpsAuditEntry, 0, len(auth.History))
	for _, h := range auth.History {
		if h.Proj != "" && checkProjectAccess(pv, h.Proj, c, false) != nil {
			continue
		}
		visibleHistory = append(visibleHistory, h)
	}
	return opsPermissionsView{
		Seq:                  auth.Seq,
		CanManagePermissions: canManage,
		ManageBlockedReason:  manageReason,
		CurrentRole:          c.Role,
		CurrentSigned:        c.Signed,
		ProdReleaseAuth:      prodDecision,
		Roles:                roles,
		ActCatalog:           slices.Clone(actCatalog),
		ProdGrants:           visibleGrants,
		Members:              slices.Clone(auth.Members),
		History:              visibleHistory,
	}
}

func (s *Server) loadProjectsForOpsFilter(ctx context.Context) (*store.ProjectsView, error) {
	if s.Log == nil {
		return nil, nil
	}
	return s.loadProjects(ctx)
}

func defaultITSMPlaceholder() opsITSMPlaceholder {
	return opsITSMPlaceholder{
		Implemented: false,
		StatusText:  "未实现",
		Title:       "ITSM · 变更与工单管理",
		Note:        "本期未实现：此处仅预留未来接管中型企业 IT 管理的 ITSM 入口位置（变更单审批、事件/故障工单、CMDB 与 SLA），当前不提供可操作按钮或工单提交。",
		ReservedModules: []opsITSMModule{
			{Key: "change", Label: "变更单审批", Status: "未实现"},
			{Key: "incident", Label: "事件 / 故障工单", Status: "未实现"},
			{Key: "cmdb", Label: "CMDB 配置项", Status: "未实现"},
			{Key: "sla", Label: "SLA 与值班响应", Status: "未实现"},
		},
	}
}

// ---------- 读接口 ----------

// opsPermissions 是 GET /api/ops/permissions：工作空间级权限矩阵、成员与变更历史读取。
func (s *Server) opsPermissions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	proj := strings.TrimSpace(r.URL.Query().Get("proj"))
	pv, err := s.loadProjectsForOpsFilter(r.Context())
	if err != nil {
		return err
	}
	if proj != "" {
		if err := checkProjectAccess(pv, proj, c, false); err != nil {
			return err
		}
	}
	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDecision, err := s.evalProdReleaseAuth(r.Context(), c, proj)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, buildOpsPermissionsView(c, pv, auth, proj, prodDecision))
	return nil
}

// projectOps 是 GET /api/projects/{id}/ops：项目级运营总览。
func (s *Server) projectOps(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	proj := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var projObj *store.ProjectRow
	for i := range pv.Projects {
		if pv.Projects[i].ID == proj {
			projObj = &pv.Projects[i]
			break
		}
	}
	if projObj == nil {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}

	byID, err := s.projectUnits(r.Context(), proj)
	if err != nil {
		return err
	}
	rv, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	relOverview, activeEnvRowsByUnit, err := s.buildOpsReleaseOverview(r, proj, byID, rv)
	if err != nil {
		return err
	}
	ppcUnits, ppcSummary, err := s.buildOpsPPCUnits(r, proj, projObj.Archived, byID, activeEnvRowsByUnit)
	if err != nil {
		return err
	}
	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDecision, err := s.evalProdReleaseAuth(r.Context(), c, proj)
	if err != nil {
		return err
	}
	audits, err := s.collectOpsConfigAudits(r.Context(), c, pv, proj, auth)
	if err != nil {
		return err
	}

	out := projectOpsView{
		ObservabilitySummary: s.opsHealth(r, proj),

		Proj:            proj,
		ProjectName:     projObj.Name,
		ProjectArchived: projObj.Archived,
		ReleaseOverview: relOverview,
		PPCUnits:        ppcUnits,
		PPCSummary:      ppcSummary,
		Permissions:     buildOpsPermissionsView(c, pv, auth, proj, prodDecision),
		ConfigAudits:    audits,
		ITSM:            defaultITSMPlaceholder(),
		ProdReleaseAuth: prodDecision,
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

type unitActiveEnvState struct {
	Env           string
	Health        string
	RuntimeStatus string
	Reason        string
}

func (s *Server) buildOpsReleaseOverview(
	r *http.Request,
	proj string,
	byID map[string]store.Unit,
	rv *store.ReleasesView,
) (opsReleaseOverview, map[string][]unitActiveEnvState, error) {
	latest := map[string]*store.ReleaseBatch{}
	latestView := map[string]releaseBatchView{}
	projBatches := make([]releaseBatchView, 0)
	for i := range rv.Batches {
		b := &rv.Batches[i]
		if b.Proj != proj {
			continue
		}
		bv := s.releaseBatchView(r, *b, byID)
		if _, ok := latest[b.Env]; !ok {
			latest[b.Env] = b
			latestView[b.Env] = bv
		}
		projBatches = append(projBatches, bv)
	}
	markCurrentEnvBatches(projBatches)

	envs := make([]releaseEnvRow, 0, len(ReleaseEnvs))
	tags := make([]domain.ReleaseEnvTag, 0, len(ReleaseEnvs))
	activeByUnit := map[string][]unitActiveEnvState{}
	summary := opsReleaseSummary{EnvTotal: len(ReleaseEnvs), BatchTotal: len(projBatches)}

	for _, env := range ReleaseEnvs {
		b := latest[env]
		row := releaseEnvRow{Env: env, Units: []releaseEnvUnitView{}, Health: "unknown"}
		if b == nil {
			row.Target = s.releaseTarget(env, nil)
			row.Reason = "账本里这个环境没有发布批次"
			summary.EnvUnknown++
			envs = append(envs, row)
			continue
		}
		row.Target = s.releaseTarget(env, b.Units)
		row.BatchID, row.At, row.Status, row.SourceBatch = b.ID, b.At, b.Status, b.SourceBatch
		if b.Mode == "gray" && b.Canary != nil {
			st := b.CanaryStatus()
			row.CanaryStatus = &st
		}
		batchView := latestView[env]
		for _, u := range batchView.Units {
			row.Units = append(row.Units, releaseEnvUnitView{
				ID: u.ID, Name: u.Name, Tag: u.Tag, Digest: u.Digest, Commit: u.Commit, URL: u.URL,
				Binary: u.Binary, LedgerStatus: u.Status, RuntimeStatus: u.RuntimeStatus, Reason: u.RuntimeReason,
			})
		}
		row.Health, row.RuntimeStatus, row.Reason = releaseEnvHealthFromView(*b, batchView, s.Pipe != nil)
		switch row.Health {
		case "ok":
			summary.EnvOnline++
		case "dead":
			summary.EnvDead++
		default:
			summary.EnvUnknown++
		}
		if b.Status == "active" {
			for _, u := range batchView.Units {
				if u.Tag != "" {
					tags = append(tags, domain.ReleaseEnvTag{Env: env, Unit: u.ID, Tag: u.Tag, Digest: u.Digest})
				}
				uHealth := row.Health
				uReason := u.RuntimeReason
				if uReason == "" {
					uReason = row.Reason
				}
				if u.RuntimeStatus == "running" {
					uHealth = "ok"
				} else if u.RuntimeStatus == "missing" {
					uHealth = "dead"
				} else if u.RuntimeStatus == "defined" || u.RuntimeStatus == "unknown" {
					uHealth = "unknown"
				}
				activeByUnit[u.ID] = append(activeByUnit[u.ID], unitActiveEnvState{
					Env: env, Health: uHealth, RuntimeStatus: u.RuntimeStatus, Reason: uReason,
				})
			}
		}
		envs = append(envs, row)
	}

	history := map[string][]string{}
	for _, u := range byID {
		v, err := s.load(r, u.ID)
		if err != nil {
			return opsReleaseOverview{}, nil, err
		}
		list := make([]string, 0, len(v.Commits))
		for _, cm := range v.Commits {
			if cm.Tag != "" {
				list = append(list, cm.Tag)
			}
		}
		history[u.ID] = list
	}
	diff := domain.DiffReleaseEnvs(tags, history, ReleaseEnvs)
	if diff == nil {
		diff = []domain.ReleaseEnvDiff{}
	}

	recent := make([]opsBatchSummary, 0, min(len(projBatches), opsMaxRecentBatch))
	incidents := make([]opsBatchSummary, 0)
	for i, b := range projBatches {
		units := make([]opsBatchUnitRef, 0, len(b.Units))
		for _, u := range b.Units {
			units = append(units, opsBatchUnitRef{
				ID: u.ID, Name: u.Name, Tag: u.Tag, Digest: u.Digest, Status: u.Status,
			})
		}
		item := opsBatchSummary{
			ID: b.ID, Env: b.Env, Mode: b.Mode, Status: b.Status,
			CurrentForEnv: b.CurrentForEnv, SupersededBy: b.SupersededBy,
			By: b.By, At: b.At, Reason: b.Reason,
			RollbackBy: b.RollbackBy, RollbackAt: b.RollbackAt, SourceBatch: b.SourceBatch,
			Units: units,
		}
		if i < opsMaxRecentBatch {
			recent = append(recent, item)
		}
		if b.Status == "failed" {
			summary.FailedCount++
			incidents = append(incidents, item)
		} else if b.Status == "rolledback" {
			summary.RolledbackCount++
			incidents = append(incidents, item)
		}
	}

	return opsReleaseOverview{
		Envs:          envs,
		Diff:          diff,
		RecentBatches: recent,
		Incidents:     incidents,
		Summary:       summary,
	}, activeByUnit, nil
}

func (s *Server) buildOpsPPCUnits(
	r *http.Request,
	proj string,
	projectArchived bool,
	byID map[string]store.Unit,
	activeByUnit map[string][]unitActiveEnvState,
) ([]opsPPCUnitView, opsPPCSummary, error) {
	bv, err := s.loadBlueprint(r.Context(), proj)
	if err != nil {
		return nil, opsPPCSummary{}, err
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return nil, opsPPCSummary{}, err
	}

	// 先汇总每个单元是否已有真实上线证据（生效批次或单元账本有效 deploy.succeeded）。
	unitIDs := make([]string, 0, len(byID))
	for id := range byID {
		unitIDs = append(unitIDs, id)
	}
	sort.Strings(unitIDs)

	views := make(map[string]*store.View, len(unitIDs))
	onlineMap := make(map[string]bool, len(unitIDs))
	for _, id := range unitIDs {
		v, err := s.load(r, id)
		if err != nil {
			return nil, opsPPCSummary{}, err
		}
		views[id] = v
		online := len(activeByUnit[id]) > 0
		if !online {
			for _, d := range v.Deploys {
				if d.Status == "success" {
					online = true
					break
				}
			}
		}
		onlineMap[id] = online
	}

	// 按蓝图依赖边建立调用方 → 被调用方清单。
	depsByFrom := map[string][]string{}
	for _, e := range bv.Edges {
		depsByFrom[e.From] = append(depsByFrom[e.From], e.To)
	}
	hasBlueprintEdges := len(bv.Edges) > 0

	out := make([]opsPPCUnitView, 0, len(unitIDs))
	var summary opsPPCSummary
	summary.Total = len(unitIDs)

	for _, id := range unitIDs {
		u := byID[id]
		v := views[id]
		item := opsPPCUnitView{
			ID:            u.ID,
			Name:          u.Name,
			Kind:          u.Kind,
			OnlineEnvs:    []string{},
			RuntimeHealth: "unknown",
			DepKnown:      hasBlueprintEdges,
			UnmetDeps:     []opsDepRef{},
		}
		if len(v.Commits) > 0 {
			h := v.Commits[0]
			item.Head = h.No
			item.Tag = h.Tag
			if h.Digest != "" && h.Tag != "" {
				item.ReadyToRelease = true
			}
		}
		for _, envState := range activeByUnit[id] {
			item.OnlineEnvs = append(item.OnlineEnvs, envState.Env)
		}
		if len(activeByUnit[id]) > 0 {
			// 汇总该单元在各生效环境上的执行侧健康结论：只要有 dead 标 dead；全 ok 标 ok；缺证据标 unknown（「判不了」）。
			anyOK, anyDead, anyUnknown := false, false, false
			reason := ""
			for _, st := range activeByUnit[id] {
				switch st.Health {
				case "ok":
					anyOK = true
				case "dead":
					anyDead = true
					if reason == "" {
						reason = st.Reason
					}
				default:
					anyUnknown = true
					if reason == "" {
						reason = st.Reason
					}
				}
			}
			switch {
			case anyDead:
				item.RuntimeHealth = "dead"
				item.RuntimeReason = reason
			case anyUnknown:
				item.RuntimeHealth = "unknown"
				item.RuntimeReason = reason
			case anyOK:
				item.RuntimeHealth = "ok"
			}
		} else if onlineMap[id] {
			item.RuntimeHealth = "unknown"
			item.RuntimeReason = "仅见历史部署事实，当前未关联到生效批次，运行态判不了"
		} else {
			item.RuntimeHealth = "unknown"
			item.RuntimeReason = "尚未上线，无运行态健康证据"
		}

		if !hasBlueprintEdges {
			item.DepReason = "蓝图尚未登记依赖关系，依赖状态判不了"
		} else {
			seenDep := map[string]bool{}
			for _, depID := range depsByFrom[id] {
				if seenDep[depID] {
					continue
				}
				seenDep[depID] = true
				if onlineMap[depID] {
					continue
				}
				depName := depID
				if target, ok := byID[depID]; ok && target.Name != "" {
					depName = target.Name
				} else if removed, ok := uv.Removed[depID]; ok && removed.Name != "" {
					depName = removed.Name + "（已作废）"
				}
				item.UnmetDeps = append(item.UnmetDeps, opsDepRef{ID: depID, Name: depName})
			}
		}

		switch {
		case projectArchived:
			item.ReleaseState = "unknown"
			item.ReleaseStateText = "判不了"
			item.Detail = "项目已归档，不再参与发布状态判定"
			summary.Unknown++
		case onlineMap[id]:
			item.ReleaseState = "online"
			item.ReleaseStateText = "已上线"
			if len(item.OnlineEnvs) > 0 {
				item.Detail = "已上线环境：" + strings.Join(item.OnlineEnvs, " / ")
			} else {
				item.Detail = "账本存在有效部署事实"
			}
			if len(item.UnmetDeps) > 0 {
				names := make([]string, 0, len(item.UnmetDeps))
				for _, d := range item.UnmetDeps {
					names = append(names, d.Name)
				}
				item.Detail += "；注意依赖尚未上线：" + strings.Join(names, "、")
			}
			summary.Online++
		case len(item.UnmetDeps) > 0:
			item.ReleaseState = "blocked_dep"
			item.ReleaseStateText = "有依赖未上线"
			names := make([]string, 0, len(item.UnmetDeps))
			for _, d := range item.UnmetDeps {
				names = append(names, d.Name)
			}
			item.Detail = "需先上线依赖单元：" + strings.Join(names, "、")
			summary.BlockedDep++
		default:
			item.ReleaseState = "pending"
			item.ReleaseStateText = "待发布"
			switch {
			case item.ReadyToRelease:
				item.Detail = fmt.Sprintf("已打 tag %s，可前往发布编排发起批次", item.Tag)
			case item.Head == "":
				item.Detail = "尚未提交，待完成交付并打 tag"
			default:
				item.Detail = fmt.Sprintf("当前 HEAD %s 尚未打 tag", item.Head)
			}
			summary.Pending++
		}
		out = append(out, item)
	}
	return out, summary, nil
}

// collectOpsConfigAudits 聚合来自账本的配置与权限变更记录（不返回任何凭据明文）。
func (s *Server) collectOpsConfigAudits(ctx context.Context, c reqCtx, pv *store.ProjectsView, proj string, auth *store.OpsAuthView) ([]opsAuditRecord, error) {
	records := make([]opsAuditRecord, 0, len(auth.History)+16)

	// 1. ops 账本：权限矩阵、生产发布授权与成员变更（按当前项目与私有项目权限边界过滤）。
	for _, h := range auth.History {
		if h.Proj != "" {
			if proj != "" && h.Proj != proj {
				continue
			}
			if checkProjectAccess(pv, h.Proj, c, false) != nil {
				continue
			}
		}
		records = append(records, opsAuditRecord{
			ID:       fmt.Sprintf("%s:%d", store.OpsLog, h.Seq),
			Ledger:   store.OpsLog,
			Seq:      h.Seq,
			At:       h.At,
			Actor:    h.Actor,
			Category: h.Category,
			Type:     h.Type,
			Target:   h.Target,
			Summary:  h.Summary,
			Reason:   h.Reason,
			Proj:     h.Proj,
		})
	}

	if s.Log == nil {
		return records, nil
	}

	// 安全策略与权限共用 ops 账本。审计摘要不展开豁免正文。
	opsFacts, err := s.Log.Load(ctx, store.OpsLog)
	if err != nil {
		return nil, err
	}
	for _, f := range opsFacts {
		if f.Type != store.FactOpsSecurityPolicyUpdated {
			continue
		}
		var p struct {
			ProjectID string `json:"projectId"`
		}
		if json.Unmarshal(f.Payload, &p) != nil || p.ProjectID != "" && (proj != "" && p.ProjectID != proj || checkProjectAccess(pv, p.ProjectID, c, false) != nil) {
			continue
		}
		records = append(records, opsAuditRecord{ID: fmt.Sprintf("%s:%d", store.OpsLog, f.Seq), Ledger: store.OpsLog, Seq: f.Seq, At: f.At, Actor: f.Actor, Type: f.Type, Category: "security", Target: "安全扫描", Summary: "更新打 Tag 安全策略", Proj: p.ProjectID})
	}
	// 2. integrations 账本：Git 凭据、通用连接器、MCP 令牌（仅元数据与掩码）。
	intFacts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return nil, err
	}
	for _, f := range intFacts {
		rec, ok := auditFromIntegrationFact(f, proj)
		if ok {
			records = append(records, rec)
		}
	}

	// 3. projects 账本：项目仓库绑定、归档/恢复、企业经验规则变更（按当前项目过滤）。
	projFacts, err := s.Log.Load(ctx, projectsLog)
	if err != nil {
		return nil, err
	}
	for _, f := range projFacts {
		rec, ok := auditFromProjectFact(f, proj)
		if ok {
			records = append(records, rec)
		}
	}

	obsFacts, err := s.Log.Load(ctx, store.ObservabilityLog)
	if err != nil {
		return nil, err
	}
	for _, f := range obsFacts {
		if f.Type != store.FactObservabilityProfileSaved && f.Type != store.FactObservabilityProfileDisabled {
			continue
		}
		var p domain.ObservabilityProfile
		if json.Unmarshal(f.Payload, &p) != nil || p.Proj == "" || (proj != "" && proj != p.Proj) || checkProjectAccess(pv, p.Proj, c, false) != nil {
			continue
		}
		records = append(records, opsAuditRecord{ID: fmt.Sprintf("%s:%d", store.ObservabilityLog, f.Seq), Ledger: store.ObservabilityLog, Seq: f.Seq, Actor: f.Actor, At: f.At, Proj: p.Proj, Category: "observability_config", Type: f.Type, Target: "监控配置 " + p.Env, Summary: "监控模式 " + p.Mode})
	}

	// 4. agents 账本：平台员工配置变更。
	agentFacts, err := s.Log.Load(ctx, agentsLog)
	if err != nil {
		return nil, err
	}
	for _, f := range agentFacts {
		if f.Type != store.FactWorkerConfigUpdated {
			continue
		}
		var p struct {
			AgentID string `json:"agentId"`
			Model   string `json:"model"`
			Enabled *bool  `json:"enabled"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		target := "平台员工 " + p.AgentID
		if p.AgentID == "" {
			target = "平台员工配置"
		}
		summary := "更新平台员工配置"
		if p.Model != "" {
			summary += "（模型：" + p.Model + "）"
		}
		records = append(records, opsAuditRecord{
			ID:       fmt.Sprintf("%s:%d", agentsLog, f.Seq),
			Ledger:   agentsLog,
			Seq:      f.Seq,
			At:       f.At,
			Actor:    f.Actor,
			Category: "worker_config",
			Type:     f.Type,
			Target:   target,
			Summary:  summary,
		})
	}

	sort.Slice(records, func(i, j int) bool {
		if records[i].At != records[j].At {
			return records[i].At > records[j].At
		}
		if records[i].Ledger != records[j].Ledger {
			return records[i].Ledger < records[j].Ledger
		}
		return records[i].Seq > records[j].Seq
	})
	if len(records) > opsMaxAuditItems {
		records = records[:opsMaxAuditItems]
	}
	return records, nil
}

func auditFromIntegrationFact(f store.Fact, proj string) (opsAuditRecord, bool) {
	base := opsAuditRecord{
		ID:       fmt.Sprintf("%s:%d", integrationsLog, f.Seq),
		Ledger:   integrationsLog,
		Seq:      f.Seq,
		At:       f.At,
		Actor:    f.Actor,
		Category: "integration",
		Type:     f.Type,
	}
	switch f.Type {
	case store.FactGitCredentialAdded, store.FactGitCredentialRotated, store.FactGitCredentialRevoked:
		var p struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
			Mask     string `json:"mask"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		action := "新增"
		if f.Type == store.FactGitCredentialRotated {
			action = "轮换"
		} else if f.Type == store.FactGitCredentialRevoked {
			action = "吊销"
		}
		base.Target = fmt.Sprintf("Git 凭据 %s（%s）", p.ID, p.Provider)
		base.Summary = fmt.Sprintf("%s Git 凭据 %s", action, p.Mask)
		return base, true
	case store.FactConnectorRegistered, store.FactConnectorUpdated, store.FactConnectorDisabled:
		var p struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		label := p.Name
		if label == "" {
			label = p.ID
		}
		action := "登记连接器"
		if f.Type == store.FactConnectorUpdated {
			action = "更新连接器"
		} else if f.Type == store.FactConnectorDisabled {
			action = "停用连接器"
		}
		base.Target = "连接器 " + label
		base.Summary = fmt.Sprintf("%s %s", action, label)
		return base, true
	case store.FactMCPTokenIssued, store.FactMCPTokenRevoked:
		var p struct {
			ID    string `json:"id"`
			Scope string `json:"scope"`
			Proj  string `json:"proj"`
			Label string `json:"label"`
			Mask  string `json:"mask"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		if proj != "" && p.Proj != "" && p.Proj != proj {
			return opsAuditRecord{}, false
		}
		action := "签发/轮换 MCP 令牌"
		if f.Type == store.FactMCPTokenRevoked {
			action = "吊销 MCP 令牌"
		}
		scopeTag := ""
		if f.Type == store.FactMCPTokenIssued {
			if p.Scope == store.MCPTokenScopeProject || (p.Scope == "" && p.Proj != "") {
				scopeTag = "（单项目 " + p.Proj + "）"
			} else {
				scopeTag = "（全项目）"
			}
		}
		detail := p.Mask
		if strings.TrimSpace(p.Label) != "" {
			if detail != "" {
				detail = strings.TrimSpace(p.Label) + " · " + detail
			} else {
				detail = strings.TrimSpace(p.Label)
			}
		}
		base.Proj = p.Proj
		base.Target = "MCP 令牌 " + p.ID
		base.Summary = strings.TrimSpace(fmt.Sprintf("%s%s %s", action, scopeTag, detail))
		return base, true
	default:
		return opsAuditRecord{}, false
	}
}

func auditFromProjectFact(f store.Fact, proj string) (opsAuditRecord, bool) {
	base := opsAuditRecord{
		ID:       fmt.Sprintf("%s:%d", projectsLog, f.Seq),
		Ledger:   projectsLog,
		Seq:      f.Seq,
		At:       f.At,
		Actor:    f.Actor,
		Category: "project_config",
		Type:     f.Type,
	}
	switch f.Type {
	case store.FactProjectRepoBound, store.FactProjectRepoUnbound:
		var p struct {
			ID   string             `json:"id"`
			Repo *store.RepoBinding `json:"repo"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		if proj != "" && p.ID != proj {
			return opsAuditRecord{}, false
		}
		base.Proj = p.ID
		base.Target = "项目仓库 " + p.ID
		if f.Type == store.FactProjectRepoBound {
			if p.Repo != nil && p.Repo.Repo != "" {
				base.Summary = fmt.Sprintf("绑定项目仓库 %s（%s）", p.Repo.Repo, p.Repo.Provider)
			} else {
				base.Summary = "绑定项目 Git 仓库"
			}
		} else {
			base.Summary = "解绑项目 Git 仓库"
		}
		return base, true
	case store.FactProjectArchived, store.FactProjectRestored:
		var p struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		if proj != "" && p.ID != proj {
			return opsAuditRecord{}, false
		}
		base.Proj = p.ID
		base.Target = "项目 " + p.ID
		base.Reason = p.Reason
		if f.Type == store.FactProjectArchived {
			base.Summary = "归档项目"
		} else {
			base.Summary = "恢复已归档项目"
		}
		return base, true
	case store.FactRuleProposed, store.FactRuleActivated, store.FactRuleRolledBack:
		var p struct {
			ID        string `json:"id"`
			ProjectID string `json:"projectId"`
			Title     string `json:"title"`
			Reason    string `json:"reason"`
		}
		_ = json.Unmarshal(f.Payload, &p)
		if proj != "" && p.ProjectID != proj {
			return opsAuditRecord{}, false
		}
		action := "提出规则候选"
		if f.Type == store.FactRuleActivated {
			action = "审核生效规则"
		} else if f.Type == store.FactRuleRolledBack {
			action = "回滚规则"
		}
		base.Proj = p.ProjectID
		base.Target = "经验规则 " + p.ID
		base.Summary = strings.TrimSpace(action + " " + p.Title)
		base.Reason = p.Reason
		return base, true
	default:
		return opsAuditRecord{}, false
	}
}

// ---------- 写接口 ----------

// updateOpsRolePolicy 是 PUT /api/ops/permissions/roles/{role}。
// 更新某个角色的标准可用动作集合，变更完整落进 ops 账本。
func (s *Server) updateOpsRolePolicy(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := opsAdminRole(c); err != nil {
		return err
	}
	targetRole := Role(strings.TrimSpace(r.PathValue("role")))
	if !targetRole.Valid() {
		return fmt.Errorf("%w：未知角色 %q", errBadRequest, r.PathValue("role"))
	}
	var in struct {
		Acts        []string `json:"acts"`
		Reason      string   `json:"reason"`
		ExpectedSeq int      `json:"expectedSeq,omitempty"`
	}
	if err := jsonDecode(r, &in); err != nil {
		return err
	}
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > opsMaxReasonRunes {
		return fmt.Errorf("%w：变更说明不超过 %d 字", errBadRequest, opsMaxReasonRunes)
	}
	seen := map[Act]bool{}
	for _, raw := range in.Acts {
		a := Act(strings.TrimSpace(raw))
		if a == "" {
			continue
		}
		if a == ActProdRelease {
			return fmt.Errorf("%w：生产发布（prodRelease）属于高风险动作，必须通过独立授权入口授予，不能写入角色常规权限矩阵", errBadRequest)
		}
		if !isStandardAct(a) {
			return fmt.Errorf("%w：未知权限动作 %q", errBadRequest, raw)
		}
		seen[a] = true
	}
	if targetRole == RoleSA {
		if !seen[ActConfig] || !seen[ActView] {
			return fmt.Errorf("%w：不能移除 SA 的配置（config）或查看（view）权限，避免权限管理锁死", errBadRequest)
		}
	}

	nextActs := make([]string, 0, len(seen))
	for _, a := range workbenchActs {
		if seen[a] {
			nextActs = append(nextActs, string(a))
		}
	}

	s.opsMu.Lock()
	defer s.opsMu.Unlock()

	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	if in.ExpectedSeq > 0 && in.ExpectedSeq != auth.Seq {
		return store.ErrSnapshotChanged
	}

	prevSet := map[string]bool{}
	for _, a := range auth.RoleActs[string(targetRole)] {
		prevSet[a] = true
	}
	nextSet := map[string]bool{}
	for _, a := range nextActs {
		nextSet[a] = true
	}
	added := make([]string, 0)
	removed := make([]string, 0)
	for _, a := range workbenchActs {
		k := string(a)
		if nextSet[k] && !prevSet[k] {
			added = append(added, k)
		} else if prevSet[k] && !nextSet[k] {
			removed = append(removed, k)
		}
	}

	pv, err := s.loadProjectsForOpsFilter(r.Context())
	if err != nil {
		return err
	}
	if len(added) == 0 && len(removed) == 0 {
		prodDec, err := s.evalProdReleaseAuth(r.Context(), c, "")
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"unchanged":   true,
			"role":        targetRole,
			"acts":        nextActs,
			"permissions": buildOpsPermissionsView(c, pv, auth, "", prodDec),
		})
		return nil
	}

	payload := store.OpsRolePolicyFact{
		Role:    string(targetRole),
		Acts:    nextActs,
		Added:   added,
		Removed: removed,
		Reason:  reason,
		By:      string(c.Role),
		At:      stampNow(),
	}
	var cond []store.AppendCondition
	if in.ExpectedSeq > 0 {
		cond = append(cond, store.AppendCondition{AfterSeq: in.ExpectedSeq})
	}
	if _, err := s.Log.Append(r.Context(), store.OpsLog, store.FactOpsRolePolicyUpdated, string(c.Role), payload, cond...); err != nil {
		return err
	}
	s.publish(store.OpsLog, store.FactOpsRolePolicyUpdated, map[string]any{
		"role": targetRole, "added": added, "removed": removed,
	})
	updated, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDec, err := s.evalProdReleaseAuth(r.Context(), c, "")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"role":        targetRole,
		"acts":        nextActs,
		"added":       added,
		"removed":     removed,
		"permissions": buildOpsPermissionsView(c, pv, updated, "", prodDec),
	})
	return nil
}

// grantProdRelease 是 POST /api/ops/permissions/prod-release：授予高风险「生产发布」单独授权。
func (s *Server) grantProdRelease(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := opsAdminRole(c); err != nil {
		return err
	}
	var in struct {
		TargetType string `json:"targetType"`
		TargetID   string `json:"targetId"`
		Proj       string `json:"proj"`
		Reason     string `json:"reason"`
	}
	if err := jsonDecode(r, &in); err != nil {
		return err
	}
	targetType := strings.TrimSpace(in.TargetType)
	targetID := strings.TrimSpace(in.TargetID)
	proj := strings.TrimSpace(in.Proj)
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > opsMaxReasonRunes {
		return fmt.Errorf("%w：授权说明不超过 %d 字", errBadRequest, opsMaxReasonRunes)
	}
	pv, err := s.loadProjectsForOpsFilter(r.Context())
	if err != nil {
		return err
	}
	if proj != "" {
		// 私有项目边界（#IL2RJE）：对非成员或只读 viewer 拦截项目级生产发布授权，返回 403 且不落任何事实。
		if err := checkProjectAccess(pv, proj, c, true); err != nil {
			return err
		}
		if err := s.requireProject(r.Context(), proj); err != nil {
			return err
		}
	}

	s.opsMu.Lock()
	defer s.opsMu.Unlock()

	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}

	var targetName, roleStr string
	switch targetType {
	case "role":
		role := Role(targetID)
		if !role.Valid() {
			return fmt.Errorf("%w：未知授权角色 %q", errBadRequest, targetID)
		}
		targetName = roleNames[role]
		roleStr = string(role)
	case "member":
		m, ok := auth.MemberByID(targetID)
		if !ok {
			return fmt.Errorf("%w：成员 %s 不存在，请先在成员列表登记", errNotFound, targetID)
		}
		targetName = m.Name
		roleStr = m.Role
	default:
		return fmt.Errorf("%w：授权对象类型只能是 role 或 member", errBadRequest)
	}

	payload := store.OpsProdReleaseAuthFact{
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		Role:       roleStr,
		Proj:       proj,
		Reason:     reason,
		By:         string(c.Role),
		At:         stampNow(),
	}
	if _, err := s.Log.Append(r.Context(), store.OpsLog, store.FactOpsProdReleaseGranted, string(c.Role), payload); err != nil {
		return err
	}
	s.publish(store.OpsLog, store.FactOpsProdReleaseGranted, map[string]any{
		"targetType": targetType, "targetId": targetID, "proj": proj,
	})
	updated, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDec, err := s.evalProdReleaseAuth(r.Context(), c, proj)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"granted":     true,
		"permissions": buildOpsPermissionsView(c, pv, updated, proj, prodDec),
	})
	return nil
}

// revokeProdRelease 是 POST /api/ops/permissions/prod-release/revoke：撤销高风险「生产发布」单独授权。
func (s *Server) revokeProdRelease(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := opsAdminRole(c); err != nil {
		return err
	}
	var in struct {
		TargetType string `json:"targetType"`
		TargetID   string `json:"targetId"`
		Proj       string `json:"proj"`
		Reason     string `json:"reason"`
	}
	if err := jsonDecode(r, &in); err != nil {
		return err
	}
	targetType := strings.TrimSpace(in.TargetType)
	targetID := strings.TrimSpace(in.TargetID)
	proj := strings.TrimSpace(in.Proj)
	reason := strings.TrimSpace(in.Reason)
	if targetType != "role" && targetType != "member" {
		return fmt.Errorf("%w：授权对象类型只能是 role 或 member", errBadRequest)
	}
	if targetID == "" {
		return fmt.Errorf("%w：缺少授权对象标识 targetId", errBadRequest)
	}
	if len([]rune(reason)) > opsMaxReasonRunes {
		return fmt.Errorf("%w：撤销说明不超过 %d 字", errBadRequest, opsMaxReasonRunes)
	}
	pv, err := s.loadProjectsForOpsFilter(r.Context())
	if err != nil {
		return err
	}
	if proj != "" {
		// 私有项目边界（#IL2RJE）：非成员或只读 viewer 不可撤销私有项目的生产发布授权，403 且不落事实。
		if err := checkProjectAccess(pv, proj, c, true); err != nil {
			return err
		}
	}

	s.opsMu.Lock()
	defer s.opsMu.Unlock()

	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	existing, ok := auth.HasActiveGrant(targetType, targetID, proj)
	if !ok {
		return fmt.Errorf("%w：未找到该对象的生效生产发布授权", errNotFound)
	}

	payload := store.OpsProdReleaseAuthFact{
		TargetType: existing.TargetType,
		TargetID:   existing.TargetID,
		TargetName: existing.TargetName,
		Role:       existing.Role,
		Proj:       existing.Proj,
		Reason:     reason,
		By:         string(c.Role),
		At:         stampNow(),
	}
	if _, err := s.Log.Append(r.Context(), store.OpsLog, store.FactOpsProdReleaseRevoked, string(c.Role), payload); err != nil {
		return err
	}
	s.publish(store.OpsLog, store.FactOpsProdReleaseRevoked, map[string]any{
		"targetType": existing.TargetType, "targetId": existing.TargetID, "proj": existing.Proj,
	})
	updated, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDec, err := s.evalProdReleaseAuth(r.Context(), c, proj)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"revoked":     true,
		"permissions": buildOpsPermissionsView(c, pv, updated, proj, prodDec),
	})
	return nil
}

// upsertOpsMember 是 POST /api/ops/members：新增或更新成员角色。
func (s *Server) upsertOpsMember(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := opsAdminRole(c); err != nil {
		return err
	}
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Role string `json:"role"`
		Note string `json:"note"`
	}
	if err := jsonDecode(r, &in); err != nil {
		return err
	}
	id := strings.TrimSpace(in.ID)
	name := strings.TrimSpace(in.Name)
	role := Role(strings.TrimSpace(in.Role))
	note := strings.TrimSpace(in.Note)
	if !opsMemberIDPattern.MatchString(id) {
		return fmt.Errorf("%w：成员 ID 需为 2–32 位字母数字、点、下划线或短横线", errBadRequest)
	}
	if name == "" || len([]rune(name)) > opsMaxNameRunes {
		return fmt.Errorf("%w：成员姓名必填且不超过 %d 字", errBadRequest, opsMaxNameRunes)
	}
	if !role.Valid() {
		return fmt.Errorf("%w：未知角色 %q", errBadRequest, in.Role)
	}
	if len([]rune(note)) > opsMaxNoteRunes {
		return fmt.Errorf("%w：备注不超过 %d 字", errBadRequest, opsMaxNoteRunes)
	}

	s.opsMu.Lock()
	defer s.opsMu.Unlock()

	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prevRole := ""
	if prev, ok := auth.MemberByID(id); ok {
		prevRole = prev.Role
	}

	payload := store.OpsMemberFact{
		ID:       id,
		Name:     name,
		Role:     string(role),
		PrevRole: prevRole,
		Note:     note,
		By:       string(c.Role),
		At:       stampNow(),
	}
	if _, err := s.Log.Append(r.Context(), store.OpsLog, store.FactOpsMemberUpdated, string(c.Role), payload); err != nil {
		return err
	}
	s.publish(store.OpsLog, store.FactOpsMemberUpdated, map[string]any{"id": id, "role": role})
	updated, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDec, err := s.evalProdReleaseAuth(r.Context(), c, "")
	if err != nil {
		return err
	}
	pv, err := s.loadProjectsForOpsFilter(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"member":      payload,
		"permissions": buildOpsPermissionsView(c, pv, updated, "", prodDec),
	})
	return nil
}

// removeOpsMember 是 DELETE /api/ops/members/{id}：移除在册成员（其成员级生产发布授权自动失效）。
func (s *Server) removeOpsMember(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := opsAdminRole(c); err != nil {
		return err
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		return fmt.Errorf("%w：缺少成员 ID", errBadRequest)
	}
	note := strings.TrimSpace(r.URL.Query().Get("reason"))
	if len([]rune(note)) > opsMaxNoteRunes {
		return fmt.Errorf("%w：移除原因不超过 %d 字", errBadRequest, opsMaxNoteRunes)
	}

	s.opsMu.Lock()
	defer s.opsMu.Unlock()

	auth, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	existing, ok := auth.MemberByID(id)
	if !ok {
		return fmt.Errorf("%w：成员 %s 不存在", errNotFound, id)
	}
	payload := store.OpsMemberFact{
		ID:   existing.ID,
		Name: existing.Name,
		Role: existing.Role,
		Note: note,
		By:   string(c.Role),
		At:   stampNow(),
	}
	if _, err := s.Log.Append(r.Context(), store.OpsLog, store.FactOpsMemberRemoved, string(c.Role), payload); err != nil {
		return err
	}
	s.publish(store.OpsLog, store.FactOpsMemberRemoved, map[string]any{"id": id})
	updated, err := s.loadOpsAuth(r.Context())
	if err != nil {
		return err
	}
	prodDec, err := s.evalProdReleaseAuth(r.Context(), c, "")
	if err != nil {
		return err
	}
	pv, err := s.loadProjectsForOpsFilter(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed":     id,
		"permissions": buildOpsPermissionsView(c, pv, updated, "", prodDec),
	})
	return nil
}

// grantProdReleaseLedgerFact 仅供测试夹具或显式授权路径复用：避免测试拼错载荷结构。
func appendProdReleaseGrantFact(ctx context.Context, st *store.Store, actor, targetType, targetID, targetName, role, proj, reason string) error {
	if st == nil {
		return errors.New("store is nil")
	}
	if err := st.Ensure(ctx, store.OpsLog); err != nil {
		return err
	}
	_, err := st.Append(ctx, store.OpsLog, store.FactOpsProdReleaseGranted, actor, store.OpsProdReleaseAuthFact{
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		Role:       role,
		Proj:       proj,
		Reason:     reason,
		By:         actor,
		At:         stampNow(),
	})
	return err
}
