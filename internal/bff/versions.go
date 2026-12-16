package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 版本视图（Gitee #IL2RJH）：把仓库上的里程碑与 issue 归属读成「每一版做到哪」。
//
// 三条约束：
//  1. 同步是人的显式动作（POST /api/versions/sync），不做后台静默轮询；
//  2. 读失败原样回显平台/凭据/网络错误，且不落任何事实——失败不能在账本上
//     冒充「同步过」；
//  3. 没有快照、里程碑列表没读完、issue 没挂里程碑，都是「判不了」，不是 0。

// MaxVersionPages 是一轮同步最多翻的页数。
//
// 上限只防「平台分页头永远说还有下一页」：撞上时保留已读内容并把 More 标出来，
// 页面会写明「计数是下限」，而不是声称读全了。
const MaxVersionPages = 10

type versionSyncRequest struct {
	Project string `json:"project"`
}

// versionViewResponse 是 GET/POST 的响应。
type versionViewResponse struct {
	domain.VersionView
	// Project 是本轮选中的项目：版本视图的仓库来自它的绑定。
	Project string `json:"project,omitempty"`
	// Repo 与 Binding 说明数据来自哪个仓库；为空表示没有可用的绑定。
	Repo    string `json:"repo,omitempty"`
	Binding string `json:"binding,omitempty"` // 没有绑定时的说明
	// Synced 表示这个仓库至少成功同步过一次。
	Synced bool `json:"synced"`
}

// selectVersionRepo 是版本仓库选择的唯一判定：两个入口（版本页、交付指标的版本筛选）
// 取同一个仓库，否则页面上的版本与指标里的版本会来自两份数据。
//
// 没有可用仓库不是「读失败」而是「判不了」：reason 说明缺哪一环，
// 调用方据此决定是 400（同步动作）还是如实显示判不了（读取路径）。
func selectVersionRepo(projects map[string]store.ProjectRow, project string) (binding *store.RepoBinding, chosen, reason string) {
	if project != "" {
		p, ok := projects[project]
		if !ok {
			return nil, project, "无法找到该项目 " + project
		}
		if p.Repo == nil {
			return nil, project, "项目 " + project + " 还没有绑定仓库，读不到里程碑"
		}
		return p.Repo, project, ""
	}
	ids := make([]string, 0, len(projects))
	for id, row := range projects {
		if row.Repo != nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, "", "还没有项目绑定仓库：版本视图读不到里程碑，先绑定仓库再同步"
	}
	sort.Strings(ids)
	return projects[ids[0]].Repo, ids[0], ""
}

// versionRepo 选出「版本视图该读哪个仓库」，把「没有可用仓库」翻成带原因的错误：
// 同步是写动作，缺仓库时应当明确拒绝，而不是回一次空快照。
func (s *Server) versionRepo(ctx context.Context, project string) (*store.RepoBinding, string, error) {
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return nil, "", err
	}
	projects := make(map[string]store.ProjectRow, len(pv.Projects))
	for _, p := range pv.Projects {
		projects[p.ID] = p
	}
	binding, chosen, reason := selectVersionRepo(projects, strings.TrimSpace(project))
	if binding == nil && reason != "" {
		return nil, chosen, fmt.Errorf("%w：%s", errBadRequest, reason)
	}
	return binding, chosen, nil
}

// loadVersionSnapshot 读这个仓库最近一次同步的结果。
func (s *Server) loadVersionSnapshot(ctx context.Context, binding *store.RepoBinding) (*domain.VersionSnapshot, error) {
	if binding == nil {
		return nil, nil
	}
	facts, err := s.sharedLog().Load(ctx, store.VersionLedger)
	if err != nil {
		return nil, err
	}
	return store.LatestVersionSnapshot(facts, binding.Provider, binding.Repo), nil
}

// versions 是 GET /api/versions。
func (s *Server) versions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	binding, project, err := s.versionRepo(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		return err
	}
	resp := versionViewResponse{Project: project}
	if binding == nil {
		resp.Binding = "还没有项目绑定仓库：版本视图读不到里程碑，先绑定仓库再同步"
		resp.VersionView = domain.BuildVersionView(nil)
	} else {
		snap, err := s.loadVersionSnapshot(r.Context(), binding)
		if err != nil {
			return err
		}
		resp.Repo, resp.Synced = binding.Repo, snap != nil
		if snap == nil {
			resp.Binding = "还没有同步过这个仓库的里程碑：数据来自 Gitee/GitLab 的显式同步，未同步时判不了"
		}
		resp.VersionView = domain.BuildVersionView(snap)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// syncVersions 是 POST /api/versions/sync：显式读一次里程碑与 issue 归属并落账。
func (s *Server) syncVersions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	var in versionSyncRequest
	// 空请求体是合法的「按默认项目同步」。
	if r.ContentLength > 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
	}
	binding, project, err := s.versionRepo(r.Context(), in.Project)
	if err != nil {
		return err
	}
	if binding == nil {
		return fmt.Errorf("%w：还没有项目绑定仓库，没有可同步的里程碑", errBadRequest)
	}
	_, baseURL, token, err := s.credentialFor(r.Context(), binding.CredentialID)
	if err != nil {
		return err
	}
	ref := scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}
	snap, err := readVersionSnapshot(r.Context(), ref)
	if err != nil {
		// 平台/凭据/网络的原文照搬：人能据此判断是 token、权限还是网络。
		// 失败不落事实：下次读到的仍是上一次成功的结论。
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	snap.ReadAt = time.Now().UTC().Format(time.RFC3339)
	snap.By = c.Role.String()
	if _, err := s.sharedLog().Append(r.Context(), store.VersionLedger, store.FactVersionSynced, c.Role.String(), snap); err != nil {
		return err
	}
	s.publish(store.VersionLedger, store.FactVersionSynced, map[string]any{
		"provider": snap.Provider, "repo": snap.Repo, "issues": len(snap.Issues),
	})
	resp := versionViewResponse{Project: project, Repo: binding.Repo, Synced: true,
		VersionView: domain.BuildVersionView(snap)}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// readVersionSnapshot 读里程碑与 issue，翻到没有下一页为止。
// 两个集合各自翻页：里程碑与 issue 的分页头互不相干。
func readVersionSnapshot(ctx context.Context, ref scm.Ref) (*domain.VersionSnapshot, error) {
	snap := &domain.VersionSnapshot{Provider: ref.Provider, Repo: ref.Repo,
		Milestones: []domain.VersionMilestone{}, Issues: []domain.VersionIssue{}}
	for page := 1; page <= MaxVersionPages; page++ {
		list, err := scm.Milestones(ctx, scmHTTPClient, ref, page)
		if err != nil {
			return nil, err
		}
		for _, m := range list.Milestones {
			snap.Milestones = append(snap.Milestones, domain.VersionMilestone{
				Title: m.Title, Description: m.Description, State: m.State, DueOn: m.DueOn, URL: m.URL,
			})
		}
		if !list.More {
			break
		}
		if page == MaxVersionPages {
			snap.MilestoneMore = true
		}
	}
	// issue 读取：Gitee 用版本视图自己的读接口（Issues 那条路仍是需求同步的只读拒绝）。
	readIssues := scm.Issues
	if ref.Provider == "gitee" {
		readIssues = scm.GiteeIssues
	}
	for page := 1; page <= MaxVersionPages; page++ {
		list, err := readIssues(ctx, scmHTTPClient, ref, page)
		if err != nil {
			return nil, err
		}
		for _, issue := range list.Issues {
			snap.Issues = append(snap.Issues, domain.VersionIssue{
				Number: issue.Number, Title: issue.Title, State: issue.State, StateRaw: issue.StateRaw,
				Milestone: issue.Milestone, Labels: issue.Labels, Assignees: issue.Assignees, URL: issue.URL,
			})
		}
		if !list.More {
			break
		}
		if page == MaxVersionPages {
			snap.IssueMore = true
		}
	}
	return snap, nil
}
