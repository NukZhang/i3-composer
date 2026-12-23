package bff

import (
	"context"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 工作空间成员权限边界（Gitee #IL2RJE）。
//
// 核心规则：
//  1. 公开/共享工作空间（!ws.Private）及非私有项目保持既有公开工作台行为，兼容存量数据与全部既有测试；
//  2. 私有工作空间（ws.Private）或空间内私有项目（proj.Private）仅对已签名且在工作空间人类成员名单内的角色开放；
//     非成员访问一律返回 403（ErrForbidden），并在任何写操作之前拦截，保证账本不留事实；
//  3. 成员权限上限受 workspace access（admin/member/viewer）与现有会话 Act 双重约束，绝不越权放大 Act。

// checkWorkspaceAccess 判定当前会话主体能否读/写指定工作空间。
func checkWorkspaceAccess(ws store.Workspace, c reqCtx, write bool) error {
	if !ws.Private {
		// 公开空间中若调用方已被显式登记为只读 viewer，同样阻止写操作；未登记或非 viewer 保持既有公开语义。
		if write && c.Signed {
			if m, ok := ws.HumanMember(c.Role.String()); ok && m.Access == store.WorkspaceAccessViewer {
				return ErrForbidden
			}
		}
		return nil
	}
	if !c.Signed {
		return ErrForbidden
	}
	m, ok := ws.HumanMember(c.Role.String())
	if !ok {
		return ErrForbidden
	}
	if write && m.Access == store.WorkspaceAccessViewer {
		return ErrForbidden
	}
	return nil
}

// checkProjectAccess 判定当前会话主体能否读/写指定项目（含空间内私有项目）。
// 项目不存在于投影时返回 nil，交由具体 handler 给出 404/400 或处理默认种子项目兼容。
func checkProjectAccess(pv *store.ProjectsView, projID string, c reqCtx, write bool) error {
	if pv == nil || projID == "" {
		return nil
	}
	proj, ok := pv.ProjectByID(projID)
	if !ok {
		return nil
	}
	if proj.Ws != "" {
		ws, hasWs := pv.WorkspaceByID(proj.Ws)
		if hasWs {
			if ws.Private || proj.Private {
				if !c.Signed {
					return ErrForbidden
				}
				m, isMember := ws.HumanMember(c.Role.String())
				if !isMember {
					return ErrForbidden
				}
				if write && m.Access == store.WorkspaceAccessViewer {
					return ErrForbidden
				}
				return nil
			}
			// 非私有项目且所属工作空间公开：若调用方在该空间被显式设为 viewer，仍限制写操作。
			if write && c.Signed {
				if m, isMember := ws.HumanMember(c.Role.String()); isMember && m.Access == store.WorkspaceAccessViewer {
					return ErrForbidden
				}
			}
			return nil
		}
	}
	// 未归属工作空间（或所属工作空间缺失）但项目自身标记为私有：仅允许项目负责人访问。
	if proj.Private {
		if !c.Signed || !strings.EqualFold(strings.TrimSpace(proj.Owner), c.Role.String()) {
			return ErrForbidden
		}
	}
	return nil
}

// hasWorkspaceAccessRestrictions 判断账本中是否存在任何私有工作空间、私有项目或只读成员约束。
// 当全部工作空间和项目都是公开且无只读成员时，读/写路径无需额外查 units 映射，避免对既有路径产生额外开销。
func hasWorkspaceAccessRestrictions(pv *store.ProjectsView) bool {
	if pv == nil {
		return false
	}
	for _, w := range pv.Workspaces {
		if w.Private {
			return true
		}
		for _, m := range w.Members {
			if m.Kind == store.MemberKindHuman && m.Access == store.WorkspaceAccessViewer {
				return true
			}
		}
	}
	for _, p := range pv.Projects {
		if p.Private {
			return true
		}
	}
	return false
}

// requireWorkspaceAccess 供 JSON 请求体携带 ws 的写入口（如 POST /api/projects）在落账前校验工作空间权限。
func (s *Server) requireWorkspaceAccess(ctx context.Context, wsID string, c reqCtx, write bool) error {
	if s.Log == nil || strings.TrimSpace(wsID) == "" {
		return nil
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	ws, ok := pv.WorkspaceByID(wsID)
	if !ok {
		return nil
	}
	return checkWorkspaceAccess(*ws, c, write)
}

// requireProjectAccess 供 JSON 请求体携带 proj 的写入口（如 POST /api/units）在落账前校验项目权限。
func (s *Server) requireProjectAccess(ctx context.Context, projID string, c reqCtx, write bool) error {
	if s.Log == nil || strings.TrimSpace(projID) == "" {
		return nil
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	return checkProjectAccess(pv, projID, c, write)
}

func isUnitScopedPath(p string) bool {
	switch {
	case p == "/api/state",
		p == "/api/overview",
		p == "/api/tasks",
		p == "/api/facts",
		p == "/api/annotations",
		p == "/api/artifacts",
		p == "/api/backlog/import",
		strings.HasPrefix(p, "/api/items/"),
		strings.HasPrefix(p, "/api/artifacts/"),
		strings.HasPrefix(p, "/api/checks/"),
		strings.HasPrefix(p, "/api/prototype-imports"),
		strings.HasPrefix(p, "/api/prototype-deliveries"):
		return true
	default:
		return false
	}
}

// checkRouteWorkspaceAccess 在 wrap 层统一拦截对私有工作空间、私有项目及其下交付单元的越权访问。
// 拦截发生在业务 handler 执行前，保证任何越权请求返回 403 且绝对不写账本事实。
func (s *Server) checkRouteWorkspaceAccess(r *http.Request, c *reqCtx) error {
	if s.Log == nil {
		return nil
	}
	p := r.URL.Path
	write := r.Method != http.MethodGet && r.Method != http.MethodHead

	// 仅针对工作空间、项目、BRD 或单元作用域路径做检查；系统/健康/会话/配置等公共入口不拦截。
	isWsRoute := strings.HasPrefix(p, "/api/workspaces/") && r.PathValue("id") != ""
	isProjRoute := strings.HasPrefix(p, "/api/projects/") && r.PathValue("id") != ""
	isBrdRoute := p == "/api/brd"
	isUnitRoute := strings.HasPrefix(p, "/api/units/") && r.PathValue("id") != ""
	isUnitQueryRoute := isUnitScopedPath(p)
	isProjQuery := (p == "/api/live" || p == "/api/sessions") && strings.TrimSpace(r.URL.Query().Get("project")) != ""
	if !isWsRoute && !isProjRoute && !isBrdRoute && !isUnitRoute && !isUnitQueryRoute && !isProjQuery {
		return nil
	}

	pv, err := s.loadProjects(r.Context())
	if err != nil {
		// 保持与原 handler 一致的错误处理（例如 sidecar 失联交由 wrap 映射为 503）。
		return err
	}
	if !hasWorkspaceAccessRestrictions(pv) {
		return nil
	}

	if isWsRoute {
		if ws, ok := pv.WorkspaceByID(r.PathValue("id")); ok {
			return checkWorkspaceAccess(*ws, *c, write)
		}
		return nil
	}
	if isProjRoute {
		return checkProjectAccess(pv, r.PathValue("id"), *c, write)
	}
	if isBrdRoute {
		return checkProjectAccess(pv, brdProj(r), *c, write)
	}
	if isProjQuery {
		return checkProjectAccess(pv, strings.TrimSpace(r.URL.Query().Get("project")), *c, false)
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
			return checkProjectAccess(pv, u.Proj, *c, write)
		}
	}
	return nil
}
