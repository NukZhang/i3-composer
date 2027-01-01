package bff

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/demo"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 v2.7 的「工作空间 → 项目」这一层。
//
// 之前项目是写死在前端的一个常量：所有交付单元挂在它下面，开不了第二个。
// 现在项目在账本里：新建、加入已有、不归入任何工作空间，都是事实。
//
// 权限：建项目 / 建工作空间是 PA 的活（ActPbc）；写 BRD 是 BA 的活（ActBrd）。

const projectsLog = "projects"

func (s *Server) loadProjects(ctx context.Context) (*store.ProjectsView, error) {
	pv, err := s.Log.LoadProjectsView(ctx)
	if err != nil {
		return nil, err
	}
	// 候选目录按配置注入，不再由投影内置演示数据（#231）。
	pv.Catalog = s.catalogView()
	return pv, nil
}

// catalogView 决定「加入已有」的候选来自哪里：
//   - I3_CATALOG_FILE 给了 JSON 文件，就用它（自定义/多租户下发）；
//   - 否则 I3_DEMO_CATALOG=0 时为空；
//   - 默认返回内置演示目录（首次体验仍能看到示例）。
func (s *Server) catalogView() store.Catalog {
	if path := strings.TrimSpace(os.Getenv("I3_CATALOG_FILE")); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return store.Catalog{}
		}
		c, err := store.ParseCatalog(raw)
		if err != nil {
			return store.Catalog{}
		}
		return c
	}
	if os.Getenv("I3_DEMO_CATALOG") == "0" {
		return store.Catalog{}
	}
	return demo.Catalog()
}

// projectExists 判定一个项目在不在账本里。
func (s *Server) projectExists(ctx context.Context, id string) (bool, error) {
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range pv.Projects {
		if p.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// projects 列出工作空间、项目与「可加入」的候选。
func (s *Server) projects(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	// 每个项目下有几个交付单元：侧栏和项目页都要用。
	count := map[string]int{}
	independent := map[string]bool{}
	for _, u := range uv.Units {
		count[u.Proj]++
		if u.Repo != nil {
			independent[u.Proj] = true
		}
	}
	// BRD 摘要：版本线在 units 日志里，项目日志只存「挂了哪份 BRD」。
	// 这里按项目重放一次，让侧栏的「v1.2 / 待建」跟着真实版本走。
	facts, err := s.sharedLog().Load(r.Context(), unitsLog)
	if err != nil {
		return err
	}
	for i := range pv.Projects {
		brd, err := store.ProjectBRD(facts, pv.Projects[i].ID)
		if err != nil {
			return err
		}
		if len(brd.Vers) > 0 {
			pv.Projects[i].BRD = &store.ProjectBRDRef{
				V: brd.V, File: pv.Projects[i].Name + " · 需求说明书", At: brd.At,
			}
		}
	}
	// 默认不列已归档项目；?archived=1 时才连归档一起返回（用于恢复入口，#231）。
	// 私有工作空间与私有项目按成员身份过滤，避免向非成员泄漏元数据（#IL2RJE）。
	workspacesOut := make([]store.Workspace, 0, len(pv.Workspaces))
	for _, ws := range pv.Workspaces {
		if checkWorkspaceAccess(ws, c, false) != nil {
			continue
		}
		workspacesOut = append(workspacesOut, ws)
	}
	projectsOut := make([]store.ProjectRow, 0, len(pv.Projects))
	includeArchived := r.URL.Query().Get("archived") == "1"
	for _, p := range pv.Projects {
		if !includeArchived && p.Archived && !p.Deleting {
			continue
		}
		if checkProjectAccess(pv, p.ID, c, false) != nil {
			continue
		}
		if independent[p.ID] {
			p.RepoMode = "multi-repo"
		}
		if p.Deleting {
			if job, err := s.loadDeleteJob(r.Context(), "project", p.ID); err == nil && job != nil && job.Status == "failed" {
				p.DeleteFailed = true
			}
		}
		projectsOut = append(projectsOut, p)
	}
	out := map[string]any{
		"seq":        pv.Seq,
		"workspaces": workspacesOut,
		"projects":   projectsOut,
		"catalog":    pv.Catalog,
		"unitCount":  count,
	}
	if s.agentSessions != nil {
		if s.agentSessions.native {
			if _, err := s.authorizeAgentSession(w, r, c, false); err == nil {
				out["nativeSessions"] = true
				goalProjects := make([]string, 0, len(projectsOut))
				for _, row := range projectsOut {
					if !row.Archived {
						goalProjects = append(goalProjects, row.ID)
					}
				}
				out["goalProjects"] = goalProjects
			}
		} else if s.agentSessions.demo {
			// 演示模式下没有唯一试点项目，因此两件事分开做：
			// 列表里每个已登记、未归档的项目都可读 Goal（goalProjects），页面据此
			// 决定当前项目是否显示「项目 Goal」卡片；同时若调用方显式给出项目
			// （路径参数或 ?project=），再按旧字段回填单个 goalProject，兼容只认
			// 该字段的前端。判定与 Goal 接口同源，避免卡片出现后点进去 404/409。
			if _, err := s.authorizeAgentSession(w, r, c, false); err == nil {
				current := c.ItemID
				if current == "" {
					current = strings.TrimSpace(r.URL.Query().Get("project"))
				}
				goalProjects := make([]string, 0, len(projectsOut))
				for _, row := range projectsOut {
					if row.Archived {
						continue
					}
					goalProjects = append(goalProjects, row.ID)
					if row.ID == current {
						out["goalProject"] = row.ID
					}
				}
				// 没有显式指定项目、且只登记了一个项目时「当前项目」没有歧义：
				// 直接下发旧字段，让不认 goalProjects 的旧页面也能显示演示的 Goal 卡片。
				// 显式指定了别的项目（含已归档）时不回填，避免把旧字段指向另一个项目。
				if current == "" && len(goalProjects) == 1 {
					out["goalProject"] = goalProjects[0]
				}
				out["goalProjects"] = goalProjects
			}
		} else if s.agentSessions.project != nil {
			principal, err := s.authorizeAgentSession(w, r, c, false)
			project := s.agentSessions.project
			// 普通项目页面只有在读权限可核实时才请求私有 Goal，避免试点之外的 403。
			if err == nil && project.allows(principal, c.Role, ActSessionRead) &&
				slices.ContainsFunc(projectsOut, func(row store.ProjectRow) bool { return row.ID == project.id }) {
				out["goalProject"] = project.id
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// uniqueID 在 base 已占用时依次试 base0、base1……，直到不重。
// 项目与工作空间都走这里：随机碰撞概率低，但账本是长期存在的，
// 撞号会静默把两条记录合成一条，事后很难看出发生过什么。
func uniqueID(base string, used map[string]bool) string {
	id := base
	for i := 0; used[id]; i++ {
		id = fmt.Sprintf("%s%d", base, i)
	}
	return id
}

type projectCreation struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Ws      string             `json:"ws"`
	Owner   string             `json:"owner"`
	Private bool               `json:"private,omitempty"`
	Start   string             `json:"start,omitempty"`
	Repo    *store.RepoBinding `json:"repo,omitempty"`
}

// createProject 新建一个项目。start=brd 时顺带建 0.1 的 BRD 草稿。
func (s *Server) createProject(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in struct {
		Name    string     `json:"name"`
		Ws      string     `json:"ws"`
		Private bool       `json:"private"`
		Start   string     `json:"start"`
		Repo    *repoInput `json:"repo"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"field": "name", "error": "请输入项目名称"})
		return nil
	}
	if len([]rune(in.Name)) > 40 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"field": "name", "error": "项目名称不能超过 40 字"})
		return nil
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > 128 {
		return fmt.Errorf("%w：Idempotency-Key 不能超过 128 字节", errBadRequest)
	}
	var opID string
	if key != "" {
		// 按字节编码请求键，避免非 UTF-8 请求头在账本 JSON 中被改写。
		opID = "project/create/" + hex.EncodeToString([]byte(key))
	}
	cmd := projectCreation{Name: in.Name, Ws: in.Ws, Owner: c.Role.String(), Private: in.Private}
	if in.Start == "brd" {
		cmd.Start = in.Start
	}
	if in.Repo != nil {
		binding, err := s.normalizeRepoBinding(r.Context(), *in.Repo)
		if err != nil {
			return err
		}
		cmd.Repo = &binding
	}
	var source repoBaselineSource
	loadSource := func() error {
		if cmd.Repo == nil {
			return nil
		}
		var err error
		source, err = s.loadRepoBaselineSource(r.Context(), *cmd.Repo)
		return err
	}
	created, err := s.appendProject(r.Context(), c, opID, cmd, loadSource)
	if err != nil {
		return err
	}
	if created.Name != cmd.Name || created.Ws != cmd.Ws || created.Start != cmd.Start || created.Owner != cmd.Owner ||
		created.Private != cmd.Private || repoBindingKey(created.Repo) != repoBindingKey(cmd.Repo) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "同一个幂等键已用于不同的项目创建请求"})
		return nil
	}
	// 项目和 BRD 分属两本账，断线重试复用已登记的项目并补齐初始 BRD。
	if created.Start == "brd" {
		if _, err := s.startBRDFor(r.Context(), created.ID, created.Name, created.Owner); err != nil {
			return err
		}
	}
	s.publish("projects", "project.created", map[string]any{"id": created.ID, "name": created.Name})
	resp := map[string]any{"id": created.ID, "name": created.Name}
	// 带仓库建项目时顺手读一遍现状：建项目那一刻人最想知道「这个仓库长什么样」。
	// 读失败不回滚项目——项目已经建成是发生的事；把失败原因原样带回，让人重试读取。
	if cmd.Repo != nil {
		var err error
		if source.ref.Provider == "" {
			// 重试命中已登记项目时无需再次验证绑定，仍给调用者一次读取结论的机会。
			err = loadSource()
		}
		if err != nil {
			resp["repoBaselineError"] = err.Error()
		} else if base, err := s.readBaseline(r.Context(), created.ID, source, c.Role.String()); err != nil {
			resp["repoBaselineError"] = err.Error()
		} else {
			if _, err := s.Log.Append(r.Context(), projectsLog, store.FactRepoBaseline, c.Role.String(), base); err != nil {
				resp["repoBaselineError"] = err.Error()
			} else {
				s.publish(projectsLog, store.FactRepoBaseline, map[string]any{"id": created.ID})
				resp["repoBaseline"] = base
			}
		}
	}
	writeJSON(w, http.StatusCreated, resp)
	return nil
}

func (s *Server) appendProject(ctx context.Context, c reqCtx, opID string, cmd projectCreation, verifyRepo func() error) (projectCreation, error) {
	base := newID("p")
	for range 8 {
		facts, err := s.Log.Load(ctx, projectsLog)
		if err != nil {
			return projectCreation{}, err
		}
		// HTTP 重试可能晚于 AppendOp 的近期查找窗口，长期去重需要核对完整账本。
		if opID != "" {
			i := slices.IndexFunc(facts, func(f store.Fact) bool { return f.OpID == opID })
			if i >= 0 {
				return decodeProjectCreation(facts[i])
			}
		}
		pv, err := store.ProjectProjects(facts)
		if err != nil {
			return projectCreation{}, err
		}
		var before []store.PendingFact
		if cmd.Ws != "" {
			ws, ok := pv.WorkspaceByID(cmd.Ws)
			if !ok {
				return projectCreation{}, fmt.Errorf("%w：工作空间 %s 不存在", errBadRequest, cmd.Ws)
			}
			// 私有工作空间或只读成员禁止在空间内建项目：落账前拦截，返回 403 且不留事实（#IL2RJE）。
			if err := checkWorkspaceAccess(*ws, c, true); err != nil {
				return projectCreation{}, err
			}
			// 在公开空间内创建私有项目时：若空间已有成员则必须为成员，若尚无人类成员则原子补入创建人为 admin，避免创建后立即无法访问。
			if cmd.Private {
				if _, isMember := ws.HumanMember(c.Role.String()); !isMember {
					if ws.HumanCount() > 0 {
						return projectCreation{}, ErrForbidden
					}
					before = append(before, store.PendingFact{
						Type: store.FactWorkspaceMemberAdded,
						Payload: store.WorkspaceMemberPayload{
							Ws: cmd.Ws, Kind: store.MemberKindHuman, ID: c.Role.String(),
							Name: roleNames[c.Role], Role: c.Role.String(), Access: store.WorkspaceAccessAdmin,
							By: c.Role.String(), At: time.Now().UTC().Format(time.RFC3339),
							Note: "创建空间内私有项目自动加入创建人",
						},
					})
				}
			}
		}
		if verifyRepo != nil {
			if err := verifyRepo(); err != nil {
				return projectCreation{}, err
			}
			verifyRepo = nil // CAS 重试复用已核验的 head。
		}
		used := make(map[string]bool, len(pv.Projects))
		for _, project := range pv.Projects {
			used[project.ID] = true
		}
		cmd.ID = uniqueID(base, used)
		// 同一个账本快照选编号和落链，多个服务实例也不会登记同一个编号。
		fact, err := s.Log.AppendOp(ctx, projectsLog, opID, store.FactProjectCreated, cmd.Owner, cmd,
			store.AppendCondition{AfterSeq: pv.Seq, Before: before})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return projectCreation{}, err
		}
		return decodeProjectCreation(fact)
	}
	return projectCreation{}, store.ErrAppendBusy
}

func decodeProjectCreation(fact store.Fact) (projectCreation, error) {
	var saved projectCreation
	if err := json.Unmarshal(fact.Payload, &saved); err != nil {
		return projectCreation{}, fmt.Errorf("读取已登记项目：%w", err)
	}
	return saved, nil
}

// startBRD 给已有项目建 0.1 的 BRD 草稿（正文是空白模板）。
func (s *Server) startBRD(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBrd); err != nil {
		return err
	}
	id := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var proj *store.ProjectRow
	for i := range pv.Projects {
		if pv.Projects[i].ID == id {
			proj = &pv.Projects[i]
		}
	}
	if proj == nil {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, id)
	}
	v, err := s.startBRDFor(r.Context(), id, proj.Name, c.Role.String())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"v": v, "proj": id})
	return nil
}

// startBRDFor 写一版 0.1 的空白模板。已有 BRD 就不重复建。
func (s *Server) startBRDFor(ctx context.Context, proj, name, by string) (string, error) {
	return s.appendBRDDraft(ctx, proj, by, brdDraft{Note: "新建 BRD：空白模板", Text: brdTemplate(name)}, true)
}

// brdTemplate 是新项目 BRD 的骨架。
//
// 它不是悦府那份的内容：新项目不该继承别人的业务。
func brdTemplate(name string) string {
	return "# " + name + " · 需求说明书\n\n" +
		"## 1. 背景\n（谁、在什么场景、现在怎么解决、痛在哪）\n\n" +
		"## 2. 目标\n（做完之后哪个数会变；不做的话哪个数不会变）\n\n" +
		"## 3. 范围\n### 3.1 做\n### 3.2 不做\n\n" +
		"## 4. 关键规则\n（贴业务方原话；拿不准的写「待确认」）\n\n" +
		"## 5. 验收口径\n（怎么算做完了）\n"
}

// createWorkspace 新建工作空间。
func (s *Server) createWorkspace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in struct {
		Name    string `json:"name"`
		Use     string `json:"use"`
		Private bool   `json:"private"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		return fmt.Errorf("%w：工作空间名称必填且不超过 40 字", errBadRequest)
	}
	if in.Use != "" && in.Use != "org" && in.Use != "team" {
		return fmt.Errorf("%w：用途只能是 org（按客户）或 team（按团队）", errBadRequest)
	}
	if err := s.Log.Ensure(r.Context(), projectsLog); err != nil {
		return err
	}
	var id string
	for range 8 {
		pv, err := s.loadProjects(r.Context())
		if err != nil {
			return err
		}
		used := map[string]bool{}
		for _, ws := range pv.Workspaces {
			used[ws.ID] = true
		}
		// 随机 id 也要查重：账本是长期的，撞号会让两个工作空间共用一条记录。
		id = uniqueID(strings.ToLower(newID("w")), used)
		createdPayload := map[string]any{"id": id, "name": in.Name, "use": in.Use}
		if in.Private {
			createdPayload["private"] = true
			// 私有工作空间创建时原子补入创建人为 admin 人类成员，避免创建后立即无法访问（#IL2RJE）。
			memberPayload := store.WorkspaceMemberPayload{
				Ws: id, Kind: store.MemberKindHuman, ID: c.Role.String(),
				Name: roleNames[c.Role], Role: c.Role.String(), Access: store.WorkspaceAccessAdmin,
				By: c.Role.String(), At: time.Now().UTC().Format(time.RFC3339),
				Note: "创建私有工作空间自动加入创建人",
			}
			_, err = s.Log.Append(r.Context(), projectsLog, store.FactWorkspaceMemberAdded, c.Role.String(), memberPayload,
				store.AppendCondition{
					AfterSeq: pv.Seq,
					Before:   []store.PendingFact{{Type: store.FactWorkspaceCreated, Payload: createdPayload}},
				})
		} else {
			_, err = s.Log.Append(r.Context(), projectsLog, store.FactWorkspaceCreated, c.Role.String(), createdPayload,
				store.AppendCondition{AfterSeq: pv.Seq})
		}
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		s.publish("projects", "workspace.created", map[string]any{"id": id, "name": in.Name, "private": in.Private})
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": in.Name, "private": in.Private})
		return nil
	}
	return store.ErrAppendBusy
}

// joinProject 把「已有项目」加进自己的侧栏。
//
// 加入不等于复制：项目还在原处、还是原来的人在管，只是出现在你的侧栏。
// 这里落一条 project.joined（shared=true），原处那条 project.created 不动。
func (s *Server) joinProject(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var cand *store.CatalogProject
	for i := range pv.Catalog.Projects {
		if pv.Catalog.Projects[i].ID == in.ID {
			cand = &pv.Catalog.Projects[i]
		}
	}
	if cand == nil {
		return fmt.Errorf("%w：候选项 %s 不存在", errBadRequest, in.ID)
	}
	for _, p := range pv.Projects {
		if p.ID == in.ID {
			return fmt.Errorf("%w：已经在侧栏里了", errBadRequest)
		}
	}
	// 原归属空间已经在账本里就挂上去，没有就留空（不替别人建空间）。
	wsID := ""
	for _, w := range pv.Workspaces {
		if w.Name == cand.Ws {
			wsID = w.ID
		}
	}
	if err := s.Log.Ensure(r.Context(), projectsLog); err != nil {
		return err
	}
	if _, err := s.Log.Append(r.Context(), projectsLog, store.FactProjectJoined, c.Role.String(), map[string]any{
		"id": cand.ID, "ws": wsID, "name": cand.Name, "owner": cand.Owner, "shared": true,
		"brd": map[string]any{"v": "v1.0", "file": cand.Name + " · 需求说明书.docx", "size": "1.6 MB", "at": "11-19 10:00"},
	}); err != nil {
		return err
	}
	s.publish("projects", "project.joined", map[string]any{"id": cand.ID, "name": cand.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": cand.ID, "name": cand.Name, "shared": true})
	return nil
}

// joinWorkspace 把一个已有工作空间加进侧栏。
func (s *Server) joinWorkspace(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var cand *store.CatalogSpace
	for i := range pv.Catalog.Spaces {
		if pv.Catalog.Spaces[i].ID == in.ID {
			cand = &pv.Catalog.Spaces[i]
		}
	}
	if cand == nil {
		return fmt.Errorf("%w：候选项 %s 不存在", errBadRequest, in.ID)
	}
	for _, w := range pv.Workspaces {
		if w.Name == cand.Name {
			return fmt.Errorf("%w：这个工作空间已经加过了", errBadRequest)
		}
	}
	if err := s.Log.Ensure(r.Context(), projectsLog); err != nil {
		return err
	}
	if _, err := s.Log.Append(r.Context(), projectsLog, store.FactWorkspaceJoined, c.Role.String(), map[string]any{
		"id": cand.ID, "name": cand.Name, "shared": true,
	}); err != nil {
		return err
	}
	s.publish("projects", "workspace.joined", map[string]any{"id": cand.ID, "name": cand.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": cand.ID, "name": cand.Name, "shared": true})
	return nil
}

// nowStamp 是「月-日 时:分」，账本里的人读时间。
func nowStamp() string {
	return time.Now().Format("01-02 15:04")
}

// newID 生成短 id：前缀 + 4 位十六进制随机数。撞了由调用方重试。
func newID(prefix string) string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}
